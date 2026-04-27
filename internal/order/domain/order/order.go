package order

import (
	"fmt"

	"github.com/pkg/errors"
)

// Order is the aggregate root for the order bounded context.
// It intentionally has no dependency on any infrastructure concern
// (no Mongo, no AMQP, no Stripe). Persistence adapters map between
// Order and their storage-specific models.
type Order struct {
	ID          string
	CustomerID  string
	Status      Status
	PaymentLink string
	Items       []*Item
}

func NewOrder(id, customerID string, status Status, paymentLink string, items []*Item) (*Order, error) {
	if id == "" {
		return nil, errors.New("empty id")
	}
	if customerID == "" {
		return nil, errors.New("empty customerID")
	}
	if !status.Valid() {
		return nil, fmt.Errorf("invalid status %q", status)
	}
	if items == nil {
		return nil, errors.New("empty items")
	}
	return &Order{
		ID:          id,
		CustomerID:  customerID,
		Status:      status,
		PaymentLink: paymentLink,
		Items:       items,
	}, nil
}

func NewPendingOrder(customerID string, items []*Item) (*Order, error) {
	if customerID == "" {
		return nil, errors.New("empty customerID")
	}
	if items == nil {
		return nil, errors.New("empty items")
	}
	return &Order{
		CustomerID: customerID,
		Status:     StatusPending,
		Items:      items,
	}, nil
}

// IsPaid reports whether the order has been marked as paid.
// Returns an error with context when the order is in any other state, which
// is convenient for callers that want to fail fast on a not-yet-paid order.
func (o *Order) IsPaid() error {
	if o.Status == StatusPaid {
		return nil
	}
	return fmt.Errorf("order status not paid, order id = %s, status = %s", o.ID, o.Status)
}
