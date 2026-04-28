// Package messaging contains the RabbitMQ-backed adapters for the payment
// service — both the inbound consumer (order.created) and the outbound
// publisher (order.paid).
package messaging

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/Nicknamezz00/gorder-v2/common/broker"
	appports "github.com/Nicknamezz00/gorder-v2/payment/app/ports"
	"github.com/Nicknamezz00/gorder-v2/payment/domain/payment"
	amqp "github.com/rabbitmq/amqp091-go"
	"go.opentelemetry.io/otel"
)

type OrderPaidPublisher struct {
	ch *amqp.Channel
}

func NewOrderPaidPublisher(ch *amqp.Channel) (*OrderPaidPublisher, error) {
	if ch == nil {
		return nil, fmt.Errorf("nil amqp channel")
	}
	return &OrderPaidPublisher{ch: ch}, nil
}

var _ appports.EventPublisher = (*OrderPaidPublisher)(nil)

type orderPaidWire struct {
	ID          string         `json:"ID"`
	CustomerID  string         `json:"CustomerID"`
	Status      string         `json:"Status"`
	PaymentLink string         `json:"PaymentLink"`
	Items       []orderItem    `json:"Items"`
}

type orderItem struct {
	ID       string `json:"ID"`
	Name     string `json:"Name"`
	Quantity int32  `json:"Quantity"`
	PriceID  string `json:"PriceID"`
}

func (p *OrderPaidPublisher) PublishOrderPaid(ctx context.Context, order *payment.Order) error {
	if order == nil {
		return fmt.Errorf("nil order")
	}
	items := make([]orderItem, 0, len(order.Items))
	for _, it := range order.Items {
		items = append(items, orderItem{
			ID:       it.ID,
			Name:     it.Name,
			Quantity: it.Quantity,
			PriceID:  it.PriceID,
		})
	}
	body, err := json.Marshal(orderPaidWire{
		ID:          order.ID,
		CustomerID:  order.CustomerID,
		Status:      order.Status,
		PaymentLink: order.PaymentLink,
		Items:       items,
	})
	if err != nil {
		return fmt.Errorf("marshal order.paid: %w", err)
	}

	tracer := otel.Tracer("rabbitmq")
	ctx, span := tracer.Start(ctx, fmt.Sprintf("rabbitmq.%s.publish", broker.EventOrderPaid))
	defer span.End()

	headers := broker.InjectRabbitMQHeaders(ctx)
	return p.ch.PublishWithContext(ctx, broker.EventOrderPaid, "", false, false, amqp.Publishing{
		ContentType:  "application/json",
		DeliveryMode: amqp.Persistent,
		Body:         body,
		Headers:      headers,
	})
}
