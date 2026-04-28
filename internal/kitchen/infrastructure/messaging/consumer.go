// Package messaging contains the RabbitMQ consumer that drives the
// kitchen's CookOrder handler.
package messaging

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Nicknamezz00/gorder-v2/common/broker"
	"github.com/Nicknamezz00/gorder-v2/kitchen/app"
	"github.com/Nicknamezz00/gorder-v2/kitchen/app/command"
	"github.com/Nicknamezz00/gorder-v2/kitchen/domain/kitchen"
	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/sirupsen/logrus"
	"go.opentelemetry.io/otel"
)

type ConsumerConfig struct {
	// HandleTimeout caps cooking + downstream notification time.
	HandleTimeout time.Duration
	// Idempotency skips re-processing messages whose MessageId we have
	// already seen. Leaving it nil disables dedup (useful in tests).
	Idempotency broker.IdempotencyStore
	// DedupeRetention bounds how long the store remembers an id.
	DedupeRetention time.Duration
}

func (c ConsumerConfig) withDefaults() ConsumerConfig {
	if c.HandleTimeout <= 0 {
		c.HandleTimeout = 60 * time.Second
	}
	if c.DedupeRetention <= 0 {
		c.DedupeRetention = 24 * time.Hour
	}
	return c
}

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
	q, err := ch.QueueDeclare("", true, false, true, false, nil)
	if err != nil {
		return nil, fmt.Errorf("declare queue: %w", err)
	}
	if err := ch.QueueBind(q.Name, "", broker.EventOrderPaid, false, nil); err != nil {
		return nil, fmt.Errorf("bind queue to %s: %w", broker.EventOrderPaid, err)
	}
	return &OrderPaidConsumer{
		app:   application,
		ch:    ch,
		queue: q,
		cfg:   cfg.withDefaults(),
	}, nil
}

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

type orderPaidWire struct {
	ID          string `json:"ID"`
	CustomerID  string `json:"CustomerID"`
	Status      string `json:"Status"`
	PaymentLink string `json:"PaymentLink"`
	Items       []struct {
		ID       string `json:"ID"`
		Name     string `json:"Name"`
		Quantity int32  `json:"Quantity"`
		PriceID  string `json:"PriceID"`
	} `json:"Items"`
}

func (c *OrderPaidConsumer) handle(parent context.Context, msg amqp.Delivery) {
	ctx := broker.ExtractRabbitMQHeaders(parent, msg.Headers)
	ctx, cancel := context.WithTimeout(ctx, c.cfg.HandleTimeout)
	defer cancel()

	tracer := otel.Tracer("rabbitmq")
	ctx, span := tracer.Start(ctx, fmt.Sprintf("rabbitmq.%s.consume", c.queue.Name))
	defer span.End()

	// Early duplicate bail-out — cheaper than cooking for 5s then
	// finding out we already cooked this order.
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

	var wire orderPaidWire
	if err := json.Unmarshal(msg.Body, &wire); err != nil {
		handleErr = broker.Fatal(fmt.Errorf("unmarshal order.paid: %w", err))
		logrus.WithError(err).Error("unmarshal order.paid message")
		if retryErr := broker.HandleRetry(ctx, c.ch, &msg, handleErr); retryErr != nil {
			logrus.WithError(retryErr).WithField("message_id", msg.MessageId).Warn("DLQ publish failed")
		}
		return
	}
	order := wireToDomain(wire)
	cmd := command.CookOrder{Order: order}

	if err := c.app.CookOrder.Handle(ctx, cmd); err != nil {
		handleErr = err
		if errors.Is(err, kitchen.ErrOrderNotPaid) {
			// Treat "not paid" as Fatal — retrying will produce the
			// same answer, and we don't want to starve cooking throughput
			// with doomed redeliveries. The publisher must reissue the
			// event if/when the order actually is paid.
			handleErr = broker.Fatal(err)
			logrus.WithField("order_id", order.ID).Warn("routing not-paid order to DLQ")
			if retryErr := broker.HandleRetry(ctx, c.ch, &msg, handleErr); retryErr != nil {
				logrus.WithError(retryErr).WithField("message_id", msg.MessageId).Warn("DLQ publish failed")
			}
			return
		}
		logrus.WithError(err).WithField("order_id", order.ID).Error("cook order failed")
		if retryErr := broker.HandleRetry(ctx, c.ch, &msg, err); retryErr != nil {
			logrus.WithError(retryErr).WithField("message_id", msg.MessageId).Warn("retry failed")
		}
		return
	}
	span.AddEvent("kitchen.order.ready")
}

func wireToDomain(w orderPaidWire) *kitchen.Order {
	items := make([]kitchen.Item, 0, len(w.Items))
	for _, it := range w.Items {
		items = append(items, kitchen.Item{
			ID:       it.ID,
			Name:     it.Name,
			Quantity: it.Quantity,
			PriceID:  it.PriceID,
		})
	}
	return &kitchen.Order{
		ID:          w.ID,
		CustomerID:  w.CustomerID,
		Status:      w.Status,
		PaymentLink: w.PaymentLink,
		Items:       items,
	}
}
