package messaging

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/Nicknamezz00/gorder-v2/common/broker"
	"github.com/Nicknamezz00/gorder-v2/order/app"
	"github.com/Nicknamezz00/gorder-v2/order/app/command"
	domain "github.com/Nicknamezz00/gorder-v2/order/domain/order"
	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/sirupsen/logrus"
	"go.opentelemetry.io/otel"
)

// ConsumerConfig holds tunables that are too environment-specific to hard
// code into the consumer.
type ConsumerConfig struct {
	// HandleTimeout caps the time spent processing a single delivery.
	HandleTimeout time.Duration
	// Idempotency dedupes redeliveries by MessageId. Leave nil for
	// tests that don't care about duplicates.
	Idempotency broker.IdempotencyStore
	// DedupeRetention bounds memory use of the idempotency store.
	DedupeRetention time.Duration
}

func (c ConsumerConfig) withDefaults() ConsumerConfig {
	if c.HandleTimeout <= 0 {
		c.HandleTimeout = 30 * time.Second
	}
	if c.DedupeRetention <= 0 {
		c.DedupeRetention = 24 * time.Hour
	}
	return c
}

// OrderPaidConsumer subscribes to the order.paid fanout exchange and
// forwards each delivery to the UpdateOrder command.
//
// Unlike the previous Listen implementation this type:
//  1. declares topology up-front and returns any error so the caller can
//     decide whether to fatal-exit or retry;
//  2. drives its main loop from the caller's context so graceful shutdown
//     actually shuts down;
//  3. checks Ack/Nack/Retry errors instead of discarding them.
type OrderPaidConsumer struct {
	app   app.Application
	ch    *amqp.Channel
	queue amqp.Queue
	cfg   ConsumerConfig
}

func NewOrderPaidConsumer(application app.Application, ch *amqp.Channel, cfg ConsumerConfig) (*OrderPaidConsumer, error) {
	if ch == nil {
		return nil, fmt.Errorf("nil amqp channel")
	}
	q, err := ch.QueueDeclare(broker.EventOrderPaid, true, false, true, false, nil)
	if err != nil {
		return nil, fmt.Errorf("declare queue %s: %w", broker.EventOrderPaid, err)
	}
	if err := ch.QueueBind(q.Name, "", broker.EventOrderPaid, false, nil); err != nil {
		return nil, fmt.Errorf("bind queue %s: %w", broker.EventOrderPaid, err)
	}
	return &OrderPaidConsumer{
		app:   application,
		ch:    ch,
		queue: q,
		cfg:   cfg.withDefaults(),
	}, nil
}

// Run blocks until ctx is cancelled or the delivery channel is closed by
// the broker. It is intended to be started via errgroup.Go from main.
func (c *OrderPaidConsumer) Run(ctx context.Context) error {
	msgs, err := c.ch.Consume(c.queue.Name, "", false, false, false, false, nil)
	if err != nil {
		return fmt.Errorf("consume %s: %w", c.queue.Name, err)
	}
	for {
		select {
		case <-ctx.Done():
			logrus.WithField("queue", c.queue.Name).Info("consumer stopping: context done")
			return nil
		case msg, ok := <-msgs:
			if !ok {
				return fmt.Errorf("consumer channel closed for %s", c.queue.Name)
			}
			c.handle(ctx, msg)
		}
	}
}

func (c *OrderPaidConsumer) handle(parent context.Context, msg amqp.Delivery) {
	ctx := broker.ExtractRabbitMQHeaders(parent, msg.Headers)
	ctx, cancel := context.WithTimeout(ctx, c.cfg.HandleTimeout)
	defer cancel()

	tracer := otel.Tracer("rabbitmq")
	ctx, span := tracer.Start(ctx, fmt.Sprintf("rabbitmq.%s.consume", c.queue.Name))
	defer span.End()

	decision, _ := broker.ShouldProcess(ctx, c.cfg.Idempotency, msg, c.cfg.DedupeRetention)
	if decision == broker.DecisionSkip {
		span.AddEvent("duplicate.skipped")
		if ackErr := msg.Ack(false); ackErr != nil {
			logrus.WithError(ackErr).WithField("message_id", msg.MessageId).Warn("ack failed on duplicate")
		}
		return
	}

	var handleErr error
	defer func() {
		if handleErr != nil {
			if nackErr := msg.Nack(false, false); nackErr != nil {
				logrus.WithError(nackErr).WithField("message_id", msg.MessageId).Warn("nack failed")
			}
			return
		}
		broker.MarkProcessed(ctx, c.cfg.Idempotency, msg, c.cfg.DedupeRetention)
		if ackErr := msg.Ack(false); ackErr != nil {
			logrus.WithError(ackErr).WithField("message_id", msg.MessageId).Warn("ack failed")
		}
	}()

	o := &domain.Order{}
	if err := json.Unmarshal(msg.Body, o); err != nil {
		handleErr = broker.Fatal(fmt.Errorf("unmarshal order.paid: %w", err))
		logrus.WithError(err).Error("unmarshal order.paid message")
		if retryErr := broker.HandleRetry(ctx, c.ch, &msg, handleErr); retryErr != nil {
			logrus.WithError(retryErr).WithField("message_id", msg.MessageId).Warn("DLQ publish failed")
		}
		return
	}
	// The wire format carries status as a string; normalise through the
	// domain enum so downstream handlers see a valid Status value.
	o.Status = domain.Status(string(o.Status))

	_, err := c.app.Commands.UpdateOrder.Handle(ctx, command.UpdateOrder{
		Order: o,
		UpdateFn: func(_ context.Context, order *domain.Order) (*domain.Order, error) {
			if err := order.IsPaid(); err != nil {
				return nil, err
			}
			return order, nil
		},
	})
	if err != nil {
		handleErr = err
		logrus.WithError(err).WithField("order_id", o.ID).Error("update order failed")
		if retryErr := broker.HandleRetry(ctx, c.ch, &msg, err); retryErr != nil {
			logrus.WithError(retryErr).WithField("message_id", msg.MessageId).Warn("retry failed")
		}
		return
	}

	span.AddEvent("order.updated")
	logrus.WithField("order_id", o.ID).Info("order.paid processed")
}
