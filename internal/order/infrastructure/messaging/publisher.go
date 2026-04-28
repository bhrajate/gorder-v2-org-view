// Package messaging implements the application outbound ports that deal
// with asynchronous event delivery. Today events are emitted through
// RabbitMQ; substituting another broker is a matter of swapping this
// adapter without touching application code.
//
// As of Phase 4 the primary delivery path is the Transactional Outbox
// (see outbox_relay.go). RabbitMQPublisher is kept as a direct-publish
// fallback but is no longer wired into CreateOrder by default.
package messaging

import (
	"context"
	"fmt"

	"github.com/Nicknamezz00/gorder-v2/common/broker"
	appports "github.com/Nicknamezz00/gorder-v2/order/app/ports"
	domain "github.com/Nicknamezz00/gorder-v2/order/domain/order"
	amqp "github.com/rabbitmq/amqp091-go"
	"go.opentelemetry.io/otel"
)

// RabbitMQPublisher publishes order domain events directly to RabbitMQ.
// Prefer the outbox relay for new code because it gives at-least-once
// delivery; use this for scenarios where you explicitly want
// fire-and-forget semantics (tests, ad-hoc diagnostics).
type RabbitMQPublisher struct {
	ch *amqp.Channel
}

func NewRabbitMQPublisher(ch *amqp.Channel) (*RabbitMQPublisher, error) {
	if ch == nil {
		return nil, fmt.Errorf("nil amqp channel")
	}
	// Declaring the queue at construction time is idempotent and keeps
	// the hot path declaration-free.
	if _, err := ch.QueueDeclare(broker.EventOrderCreated, true, false, false, false, nil); err != nil {
		return nil, fmt.Errorf("declare queue %s: %w", broker.EventOrderCreated, err)
	}
	return &RabbitMQPublisher{ch: ch}, nil
}

var _ appports.EventPublisher = (*RabbitMQPublisher)(nil)

func (p *RabbitMQPublisher) PublishOrderCreated(ctx context.Context, order *domain.Order) error {
	body, err := EncodeOrderCreated(order)
	if err != nil {
		return fmt.Errorf("encode order.created: %w", err)
	}

	tracer := otel.Tracer("rabbitmq")
	ctx, span := tracer.Start(ctx, fmt.Sprintf("rabbitmq.%s.publish", broker.EventOrderCreated))
	defer span.End()

	headers := broker.InjectRabbitMQHeaders(ctx)
	return p.ch.PublishWithContext(ctx, "", broker.EventOrderCreated, false, false, amqp.Publishing{
		ContentType:  "application/json",
		DeliveryMode: amqp.Persistent,
		Body:         body,
		Headers:      headers,
	})
}
