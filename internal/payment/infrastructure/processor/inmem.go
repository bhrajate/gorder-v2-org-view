package processor

import (
	"context"

	appports "github.com/Nicknamezz00/gorder-v2/payment/app/ports"
	"github.com/Nicknamezz00/gorder-v2/payment/domain/payment"
)

// InMemory is a no-op payment gateway useful for tests and local smoke runs
// where an actual Stripe key is not available.
type InMemory struct{}

func NewInMemory() *InMemory { return &InMemory{} }

var _ appports.PaymentGateway = (*InMemory)(nil)

func (InMemory) CreatePaymentLink(_ context.Context, order *payment.Order) (string, error) {
	return "inmem-payment-link:" + order.ID, nil
}
