// Package kitchen is the domain layer of the kitchen bounded context.
// The kitchen's single responsibility is: given a paid order, cook it
// and notify the order service once it is ready. No external SDKs here.
package kitchen

import "errors"

// Order is the kitchen's view of the subset of an order it needs to cook.
// It deliberately omits payment-specific fields (stripe IDs, etc.) that
// are irrelevant to cooking.
type Order struct {
	ID          string
	CustomerID  string
	Status      string
	PaymentLink string
	Items       []Item
}

// Item is what the cook sees on the ticket.
type Item struct {
	ID       string
	Name     string
	Quantity int32
	PriceID  string
}

// ErrOrderNotPaid is returned when the kitchen receives a non-paid order.
// The kitchen must refuse to cook it and let the caller decide whether
// this is a programming error or a race with an upstream publisher.
var ErrOrderNotPaid = errors.New("order not paid, cannot cook")

const (
	StatusPaid  = "paid"
	StatusReady = "ready"
)
