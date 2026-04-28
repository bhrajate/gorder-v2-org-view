package messaging

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/Nicknamezz00/gorder-v2/common/broker"
	"github.com/Nicknamezz00/gorder-v2/payment/app"
	"github.com/Nicknamezz00/gorder-v2/payment/app/command"
	"github.com/Nicknamezz00/gorder-v2/payment/domain/payment"
	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/sirupsen/logrus"
	"go.opentelemetry.io/otel"
)

type ConsumerConfig struct {
	HandleTimeout time.Duration
	// Idempotency, if non-nil, is used to detect duplicate deliveries
	// keyed by amqp.Delivery.MessageId. Leave nil to opt out of
	// dedup (appropriate when downstream already handles duplicates).
	Idempotency broker.IdempotencyStore
	// DedupeRetention is how long a message id stays remembered.
	// Must exceed the broker's longest redelivery window including
	// DLQ round-trips; 24h is usually safe.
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

// OrderCreatedConsumer consumes order.created messages and drives the
// CreatePayment use case. It is the mirror of the order service's
// publisher and must tolerate the wire schema emitted there.
type OrderCreatedConsumer struct {
	app   app.Application
	ch    *amqp.Channel
	queue amqp.Queue
	cfg   ConsumerConfig
}

func NewOrderCreatedConsumer(application app.Application, ch *amqp.Channel, cfg ConsumerConfig) (*OrderCreatedConsumer, error) {
	if ch == nil {
		return nil, fmt.Errorf("nil amqp channel")
	}
	q, err := ch.QueueDeclare(broker.EventOrderCreated, true, false, false, false, nil)
	if err != nil {
		return nil, fmt.Errorf("declare queue %s: %w", broker.EventOrderCreated, err)
	}
	return &OrderCreatedConsumer{
		app:   application,
		ch:    ch,
		queue: q,
		cfg:   cfg.withDefaults(),
	}, nil
}

// Run blocks until ctx is cancelled or the delivery channel is closed.
func (c *OrderCreatedConsumer) Run(ctx context.Context) error {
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

// orderCreatedWire mirrors the schema produced by the order service's
// RabbitMQPublisher. Keeping this as a local struct (rather than importing
// orderpb here) isolates wire format evolution.
type orderCreatedWire struct {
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

func (c *OrderCreatedConsumer) handle(parent context.Context, msg amqp.Delivery) {
	ctx := broker.ExtractRabbitMQHeaders(parent, msg.Headers)
	ctx, cancel := context.WithTimeout(ctx, c.cfg.HandleTimeout)
	defer cancel()

	tracer := otel.Tracer("rabbitmq")
	ctx, span := tracer.Start(ctx, fmt.Sprintf("rabbitmq.%s.consume", c.queue.Name))
	defer span.End()

	// Idempotency check runs BEFORE tracing-heavy work so duplicates
	// cost nothing more than an index lookup. Any store error is
	// treated as "unknown", falling through to process.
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
		// Mark AFTER successful handling so a transient failure
		// doesn't accidentally poison the dedupe cache.
		broker.MarkProcessed(ctx, c.cfg.Idempotency, msg, c.cfg.DedupeRetention)
		if ackErr := msg.Ack(false); ackErr != nil {
			logrus.WithError(ackErr).WithField("message_id", msg.MessageId).Warn("ack failed")
		}
	}()

	var wire orderCreatedWire
	if err := json.Unmarshal(msg.Body, &wire); err != nil {
		// Malformed payload will never succeed on retry: mark Fatal
		// so HandleRetry routes it straight to the DLQ.
		handleErr = broker.Fatal(fmt.Errorf("unmarshal order.created: %w", err))
		logrus.WithError(err).Error("unmarshal order.created message")
		if retryErr := broker.HandleRetry(ctx, c.ch, &msg, handleErr); retryErr != nil {
			logrus.WithError(retryErr).WithField("message_id", msg.MessageId).Warn("DLQ publish failed")
		}
		return
	}
	order := wireToDomain(wire)

	if _, err := c.app.Commands.CreatePayment.Handle(ctx, command.CreatePayment{Order: order}); err != nil {
		handleErr = err
		logrus.WithError(err).WithField("order_id", order.ID).Error("create payment failed")
		if retryErr := broker.HandleRetry(ctx, c.ch, &msg, err); retryErr != nil {
			logrus.WithError(retryErr).WithField("message_id", msg.MessageId).Warn("retry failed")
		}
		return
	}
	span.AddEvent("payment.created")
	logrus.WithField("order_id", order.ID).Info("order.created processed")
}

func wireToDomain(w orderCreatedWire) *payment.Order {
	items := make([]payment.Item, 0, len(w.Items))
	for _, it := range w.Items {
		items = append(items, payment.Item{
			ID:       it.ID,
			Name:     it.Name,
			Quantity: it.Quantity,
			PriceID:  it.PriceID,
		})
	}
	return &payment.Order{
		ID:          w.ID,
		CustomerID:  w.CustomerID,
		Status:      w.Status,
		PaymentLink: w.PaymentLink,
		Items:       items,
	}
}
