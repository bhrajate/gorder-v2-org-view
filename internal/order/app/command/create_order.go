package command

import (
	"context"

	"github.com/Nicknamezz00/gorder-v2/common/decorator"
	"github.com/Nicknamezz00/gorder-v2/order/app/ports"
	domain "github.com/Nicknamezz00/gorder-v2/order/domain/order"
	"github.com/pkg/errors"
	"github.com/sirupsen/logrus"
)

// CreateOrder is a write-side use case that accepts a customer id and a
// list of requested items, validates stock, and persists a pending
// order. The persistence adapter atomically writes an order.created
// event to the transactional outbox; a relay goroutine publishes it.
//
// This handler therefore does not take an EventPublisher anymore — the
// aggregate records the event and the repository handles durability.
// Service code composing use cases must NOT try to publish from here
// or "at-least-once" degrades silently to "maybe-at-least-once".
type CreateOrder struct {
	CustomerID string
	Items      []*domain.ItemSpec
}

type CreateOrderResult struct {
	OrderID string
}

type CreateOrderHandler decorator.CommandHandler[CreateOrder, *CreateOrderResult]

// OrderCreatedEncoder is the injection seam that lets the application
// package record the domain event with the final wire payload already
// serialised. Infrastructure supplies messaging.EncodeOrderCreated;
// tests can supply a pass-through.
type OrderCreatedEncoder func(order *domain.Order) ([]byte, error)

type createOrderHandler struct {
	orderRepo domain.Repository
	stock     ports.StockService
	encode    OrderCreatedEncoder
}

func NewCreateOrderHandler(
	orderRepo domain.Repository,
	stock ports.StockService,
	encode OrderCreatedEncoder,
	logger *logrus.Entry,
	metricClient decorator.MetricsClient,
) CreateOrderHandler {
	if orderRepo == nil {
		panic("nil orderRepo")
	}
	if stock == nil {
		panic("nil stock service")
	}
	if encode == nil {
		panic("nil order created encoder")
	}
	return decorator.ApplyCommandDecorators[CreateOrder, *CreateOrderResult](
		createOrderHandler{
			orderRepo: orderRepo,
			stock:     stock,
			encode:    encode,
		},
		logger,
		metricClient,
	)
}

func (c createOrderHandler) Handle(ctx context.Context, cmd CreateOrder) (*CreateOrderResult, error) {
	validItems, err := c.validate(ctx, cmd.Items)
	if err != nil {
		return nil, err
	}
	pendingOrder, err := domain.NewPendingOrder(cmd.CustomerID, validItems)
	if err != nil {
		return nil, err
	}
	created, err := c.orderRepo.Create(ctx, pendingOrder)
	if err != nil {
		return nil, err
	}

	// Record the domain event on the aggregate AFTER Create because we
	// only know the generated id here. Persist it via the repository
	// (via EventFlusher below) so the outbox row exists in the same
	// database the order lives in — that, plus the relay, gives us
	// at-least-once delivery even if the process crashes now.
	payload, err := c.encode(created)
	if err != nil {
		return nil, errors.Wrap(err, "encode order.created payload")
	}
	created.RecordCreated(payload)
	if err := flushEventsBestEffort(ctx, c.orderRepo, created); err != nil {
		// Flush failures are non-fatal to the user — the order IS
		// persisted — but operationally visible: downstream services
		// will not see the order.created event until an operator
		// backfills it.
		logrus.WithError(err).WithField("order_id", created.ID).
			Warn("failed to persist order.created to outbox; downstream will not see this order")
	}

	return &CreateOrderResult{OrderID: created.ID}, nil
}

// EventFlusher is an optional interface a Repository can implement to
// persist domain events after creation. The Mongo adapter implements
// it by writing into the outbox collection; the in-memory adapter
// simply discards events (acceptable because tests that care swap it
// for a fake).
type EventFlusher interface {
	FlushEvents(ctx context.Context, order *domain.Order) error
}

func flushEventsBestEffort(ctx context.Context, repo domain.Repository, order *domain.Order) error {
	flusher, ok := repo.(EventFlusher)
	if !ok {
		// Drain the events so they don't pile up on the aggregate if
		// the caller reuses it. They are lost in this branch — that's
		// the deliberate trade-off for in-memory repos used in tests.
		_ = order.PullEvents()
		return nil
	}
	return flusher.FlushEvents(ctx, order)
}

func (c createOrderHandler) validate(ctx context.Context, items []*domain.ItemSpec) ([]*domain.Item, error) {
	if len(items) == 0 {
		return nil, errors.New("must have at least one item")
	}
	merged := packItems(items)
	priced, err := c.stock.CheckIfItemsInStock(ctx, merged)
	if err != nil {
		return nil, err
	}
	return priced, nil
}

func packItems(items []*domain.ItemSpec) []*domain.ItemSpec {
	merged := make(map[string]int32)
	for _, item := range items {
		merged[item.ID] += item.Quantity
	}
	res := make([]*domain.ItemSpec, 0, len(merged))
	for id, quantity := range merged {
		res = append(res, &domain.ItemSpec{
			ID:       id,
			Quantity: quantity,
		})
	}
	return res
}
