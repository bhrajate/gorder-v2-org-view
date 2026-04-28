package order

import (
	"fmt"

	"github.com/pkg/errors"
)

// Order is the aggregate root for the order bounded context.
// It intentionally has no dependency on any infrastructure concern
// (no Mongo, no AMQP, no Stripe). Persistence adapters map between
// Order and their storage-specific models.
//
// The aggregate is also the single author of its Events: state
// mutations push Events onto a pending slice which the repository
// drains (atomically with the state write) to persist into the
// outbox. Consumers should not construct events out-of-band.
type Order struct {
	ID          string
	CustomerID  string
	Status      Status
	PaymentLink string
	Items       []*Item

	// pending are domain events produced by the last mutation(s) and
	// not yet handed to a repository. They are never persisted on the
	// aggregate itself — repositories call PullEvents during save.
	pending []Event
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

// RecordCreated is called after the aggregate has been persisted for
// the first time (so o.ID is populated). It queues an order.created
// event for the outbox. Payload is produced by the caller because the
// domain does not own the wire format.
func (o *Order) RecordCreated(payload []byte) {
	o.pending = append(o.pending, NewEvent(o.ID, EventOrderCreated, payload))
}

// PullEvents returns and clears the pending events. Repositories call
// this after a successful state write so the events can be queued on
// the outbox inside the same transaction.
func (o *Order) PullEvents() []Event {
	if len(o.pending) == 0 {
		return nil
	}
	out := o.pending
	o.pending = nil
	return out
}
