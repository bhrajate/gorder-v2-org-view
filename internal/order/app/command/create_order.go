package command

import (
	"context"

	"github.com/Nicknamezz00/gorder-v2/common/decorator"
	"github.com/Nicknamezz00/gorder-v2/order/app/ports"
	domain "github.com/Nicknamezz00/gorder-v2/order/domain/order"
	"github.com/pkg/errors"
	"github.com/sirupsen/logrus"
)

// CreateOrder is a write-side use case that accepts a customer id and a list
// of requested items, validates stock, persists a pending order and publishes
// an OrderCreated event.
type CreateOrder struct {
	CustomerID string
	Items      []*domain.ItemSpec
}

type CreateOrderResult struct {
	OrderID string
}

type CreateOrderHandler decorator.CommandHandler[CreateOrder, *CreateOrderResult]

type createOrderHandler struct {
	orderRepo domain.Repository
	stock     ports.StockService
	events    ports.EventPublisher
}

func NewCreateOrderHandler(
	orderRepo domain.Repository,
	stock ports.StockService,
	events ports.EventPublisher,
	logger *logrus.Entry,
	metricClient decorator.MetricsClient,
) CreateOrderHandler {
	if orderRepo == nil {
		panic("nil orderRepo")
	}
	if stock == nil {
		panic("nil stock service")
	}
	if events == nil {
		panic("nil event publisher")
	}
	return decorator.ApplyCommandDecorators[CreateOrder, *CreateOrderResult](
		createOrderHandler{
			orderRepo: orderRepo,
			stock:     stock,
			events:    events,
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

	if err := c.events.PublishOrderCreated(ctx, created); err != nil {
		return nil, errors.Wrap(err, "publish order.created")
	}

	return &CreateOrderResult{OrderID: created.ID}, nil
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
