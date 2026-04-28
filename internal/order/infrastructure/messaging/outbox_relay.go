package messaging

import (
	"context"
	"fmt"
	"time"

	"github.com/Nicknamezz00/gorder-v2/common/broker"
	"github.com/Nicknamezz00/gorder-v2/order/infrastructure/persistence"
	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/sirupsen/logrus"
	"go.opentelemetry.io/otel"
)

// OutboxStore is the thin subset of the Mongo repository the relay
// needs. Declaring it as an interface here (rather than depending on
// *persistence.MongoOrderRepository directly) keeps the messaging
// package free of Mongo-specific types and lets tests substitute a
// fake.
type OutboxStore interface {
	FetchPending(ctx context.Context, limit int64) ([]persistence.OutboxRecord, error)
	Ack(ctx context.Context, id string) error
	Fail(ctx context.Context, id string, publishErr error) error
}

// OutboxRelayConfig tunes the relay's polling cadence and batch size.
// Defaults were chosen to keep idle cost negligible while still
// flushing bursts in well under a second of wall-clock latency.
type OutboxRelayConfig struct {
	// PollInterval is how often the relay wakes up when there is
	// nothing to publish. A batch that produces work immediately loops
	// without sleeping so throughput can spike as needed.
	PollInterval time.Duration
	// BatchSize bounds how many rows are published per wake-up so a
	// large backlog cannot starve the shutdown signal.
	BatchSize int64
}

func (c OutboxRelayConfig) withDefaults() OutboxRelayConfig {
	if c.PollInterval <= 0 {
		c.PollInterval = 2 * time.Second
	}
	if c.BatchSize <= 0 {
		c.BatchSize = 100
	}
	return c
}

// OutboxRelay drains the outbox collection and publishes pending
// events to RabbitMQ. It is expected to run as a single goroutine per
// service instance; multiple instances are safe because Ack is
// idempotent, but in that case the broker will see duplicates —
// consumers must therefore be idempotent (we enforce this in PR-2).
type OutboxRelay struct {
	store OutboxStore
	ch    *amqp.Channel
	cfg   OutboxRelayConfig
}

func NewOutboxRelay(store OutboxStore, ch *amqp.Channel, cfg OutboxRelayConfig) *OutboxRelay {
	if store == nil {
		panic("nil outbox store")
	}
	if ch == nil {
		panic("nil amqp channel")
	}
	return &OutboxRelay{store: store, ch: ch, cfg: cfg.withDefaults()}
}

// Run blocks until ctx is cancelled. It returns nil on a clean stop.
// Transient DB/broker errors are logged and the loop continues —
// permanent errors surface through a still-growing backlog that
// monitoring should alert on.
func (r *OutboxRelay) Run(ctx context.Context) error {
	logrus.WithField("poll_interval", r.cfg.PollInterval).Info("outbox relay started")
	ticker := time.NewTicker(r.cfg.PollInterval)
	defer ticker.Stop()

	for {
		// Drain as much as possible before going to sleep. This keeps
		// latency low during bursts without raising idle CPU.
		for {
			n, err := r.drainOnce(ctx)
			if err != nil {
				logrus.WithError(err).Warn("outbox drain failed; will retry")
				break
			}
			if n == 0 {
				break
			}
		}
		select {
		case <-ctx.Done():
			logrus.Info("outbox relay stopping")
			return nil
		case <-ticker.C:
		}
	}
}

// drainOnce publishes one batch; returns the number of rows processed
// (both acked and failed) so the caller knows whether more work might
// be waiting. Errors fetching from the store abort the batch.
func (r *OutboxRelay) drainOnce(ctx context.Context) (int, error) {
	rows, err := r.store.FetchPending(ctx, r.cfg.BatchSize)
	if err != nil {
		return 0, fmt.Errorf("fetch pending: %w", err)
	}
	for _, row := range rows {
		r.publish(ctx, row)
	}
	return len(rows), nil
}

// publish attempts a single delivery to RabbitMQ and records the
// outcome. We open an OTel span per message so that a trace launched
// by the caller of CreateOrder can be tied back to the eventual
// publish, even though it happens on a different goroutine.
func (r *OutboxRelay) publish(ctx context.Context, row persistence.OutboxRecord) {
	tracer := otel.Tracer("rabbitmq")
	ctx, span := tracer.Start(ctx, fmt.Sprintf("rabbitmq.outbox.publish.%s", row.Type))
	defer span.End()

	var exchange, routingKey string
	switch row.Type {
	case string(domainOrderCreatedType):
		// order.created is a direct exchange with a queue bound by
		// the same name; the broker.Connect bootstrap declares both.
		exchange = ""
		routingKey = broker.EventOrderCreated
	default:
		// Unknown event type: mark the row as failed so the backlog
		// stays small, but log loudly. Adding a new event means
		// adding a case here — fail-closed is safer than silent drop.
		logrus.WithField("event_type", row.Type).
			Error("unknown outbox event type; leaving row for manual inspection")
		if err := r.store.Fail(ctx, row.ID, fmt.Errorf("unknown event type %s", row.Type)); err != nil {
			logrus.WithError(err).Warn("outbox Fail update failed")
		}
		return
	}

	headers := broker.InjectRabbitMQHeaders(ctx)
	// message_id carries the domain event id so consumers can
	// deduplicate (see PR-2). Two relays acking the same row both
	// cause only one "published" flag flip, but the broker will see
	// the event twice — consumers MUST treat message_id as unique.
	err := r.ch.PublishWithContext(ctx, exchange, routingKey, false, false, amqp.Publishing{
		ContentType:  "application/json",
		DeliveryMode: amqp.Persistent,
		Body:         row.Payload,
		Headers:      headers,
		MessageId:    row.EventID,
	})
	if err != nil {
		logrus.WithError(err).WithFields(logrus.Fields{
			"event_id":      row.EventID,
			"aggregate_id":  row.AggregateID,
			"attempt_count": row.Attempts + 1,
		}).Warn("outbox publish failed; scheduling retry")
		if failErr := r.store.Fail(ctx, row.ID, err); failErr != nil {
			logrus.WithError(failErr).Warn("outbox Fail update failed")
		}
		return
	}
	if err := r.store.Ack(ctx, row.ID); err != nil {
		// The publish succeeded but we could not record it. The same
		// event WILL publish again next loop — consumer idempotency
		// is the reason this is acceptable rather than catastrophic.
		logrus.WithError(err).WithField("event_id", row.EventID).
			Warn("outbox Ack update failed; duplicate publish expected")
	}
}

// domainOrderCreatedType mirrors domain.EventOrderCreated without
// importing the domain package (avoiding a cycle through the order
// domain just to read a constant). If you add new event types in the
// domain, update the switch in publish() too.
const domainOrderCreatedType = "order.created"
