// Package messaging implements the application outbound ports that deal
// with asynchronous event delivery. Today events are emitted through
// RabbitMQ; substituting another broker is a matter of swapping this
// adapter without touching application code.
package messaging

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/Nicknamezz00/gorder-v2/common/broker"
	appports "github.com/Nicknamezz00/gorder-v2/order/app/ports"
	domain "github.com/Nicknamezz00/gorder-v2/order/domain/order"
	amqp "github.com/rabbitmq/amqp091-go"
	"go.opentelemetry.io/otel"
)

// RabbitMQPublisher publishes order domain events to RabbitMQ.
// It assumes the target exchange / queue are declared at startup by the
// broker bootstrap — it never declares topology in the hot path.
type RabbitMQPublisher struct {
	ch *amqp.Channel
}

func NewRabbitMQPublisher(ch *amqp.Channel) (*RabbitMQPublisher, error) {
	if ch == nil {
		return nil, fmt.Errorf("nil amqp channel")
	}
	// Declaring the queue once at construction time mirrors the previous
	// behaviour (which did it on every Handle call) without the per-request
	// overhead. It is also idempotent: AMQP will simply return the existing
	// queue's definition.
	if _, err := ch.QueueDeclare(broker.EventOrderCreated, true, false, false, false, nil); err != nil {
		return nil, fmt.Errorf("declare queue %s: %w", broker.EventOrderCreated, err)
	}
	return &RabbitMQPublisher{ch: ch}, nil
}

var _ appports.EventPublisher = (*RabbitMQPublisher)(nil)

// orderCreatedPayload is the wire format for the order.created event.
// Kept here (not in domain) because wire formats are an infrastructure
// concern — domain.Order could evolve independently from the schema other
// services consume.
type orderCreatedPayload struct {
	ID          string           `json:"ID"`
	CustomerID  string           `json:"CustomerID"`
	Status      string           `json:"Status"`
	PaymentLink string           `json:"PaymentLink"`
	Items       []orderItemWire  `json:"Items"`
}

type orderItemWire struct {
	ID       string `json:"ID"`
	Name     string `json:"Name"`
	Quantity int32  `json:"Quantity"`
	PriceID  string `json:"PriceID"`
}

func (p *RabbitMQPublisher) PublishOrderCreated(ctx context.Context, order *domain.Order) error {
	if order == nil {
		return fmt.Errorf("nil order")
	}
	body, err := json.Marshal(toWire(order))
	if err != nil {
		return fmt.Errorf("marshal order.created: %w", err)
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

func toWire(o *domain.Order) orderCreatedPayload {
	items := make([]orderItemWire, 0, len(o.Items))
	for _, it := range o.Items {
		items = append(items, orderItemWire{
			ID:       it.ID,
			Name:     it.Name,
			Quantity: it.Quantity,
			PriceID:  it.PriceID,
		})
	}
	return orderCreatedPayload{
		ID:          o.ID,
		CustomerID:  o.CustomerID,
		Status:      string(o.Status),
		PaymentLink: o.PaymentLink,
		Items:       items,
	}
}
