// Package payment is the domain layer of the payment bounded context.
// It depends only on the standard library and pure helper modules —
// no Stripe, no protobuf, no AMQP — so that business rules can evolve
// independently of the adapters in internal/payment/infrastructure.
package payment

// Order is the read-only snapshot of an Order that the payment context
// cares about. We deliberately do not import orderpb here: the upstream
// wire format is an infrastructure concern that must be translated at
// the boundary (ports / messaging adapters).
type Order struct {
	ID          string
	CustomerID  string
	Status      string
	PaymentLink string
	Items       []Item
}

// Item carries the catalogue fields needed to build a payment session.
type Item struct {
	ID       string
	Name     string
	Quantity int32
	PriceID  string
}
