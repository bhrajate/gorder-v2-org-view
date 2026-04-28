// Package ports declares outbound interfaces for the stock application.
package ports

import "context"

// PriceLookup translates a catalogue product id into the price id that
// downstream services (e.g. the payment gateway) expect. In production
// this is implemented by a Stripe adapter; in tests an inmem fake.
//
// Keeping this as a stock-local port means the application layer never
// imports a Stripe SDK, and the domain layer certainly doesn't.
type PriceLookup interface {
	GetPriceByProductID(ctx context.Context, productID string) (priceID string, err error)
}

// Locker is a distributed lock abstraction used to serialise stock
// reservations for the same product. Using a port rather than depending
// directly on redis means tests can supply a no-op implementation.
type Locker interface {
	Lock(ctx context.Context, key string) error
	Unlock(ctx context.Context, key string) error
}
