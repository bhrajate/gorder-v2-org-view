// Package ports declares the outbound interfaces the payment application
// layer depends on. Concrete implementations live under
// internal/payment/infrastructure.
package ports

import (
	"context"

	"github.com/Nicknamezz00/gorder-v2/payment/domain/payment"
)

// PaymentGateway is how the application creates an externally-hosted
// checkout session (Stripe today; could be another PSP tomorrow).
// The returned string is the URL the customer should be redirected to.
type PaymentGateway interface {
	CreatePaymentLink(ctx context.Context, order *payment.Order) (redirectURL string, err error)
}

// OrderService is how the application tells the order bounded context
// that the payment link has been generated so the order row reflects it.
type OrderService interface {
	UpdateOrder(ctx context.Context, order *payment.Order) error
}

// EventPublisher emits payment domain events. Today the only event is
// "order paid"; that could expand (refunded, failed, etc.).
type EventPublisher interface {
	PublishOrderPaid(ctx context.Context, order *payment.Order) error
}
