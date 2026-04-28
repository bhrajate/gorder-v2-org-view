// Package ports declares the outbound interfaces the kitchen application
// depends on.
package ports

import (
	"context"

	"github.com/Nicknamezz00/gorder-v2/kitchen/domain/kitchen"
)

// OrderService is how the kitchen reports back that an order is ready.
// Today the implementation calls order-svc over gRPC; that detail never
// leaks into application code.
type OrderService interface {
	MarkOrderReady(ctx context.Context, order *kitchen.Order) error
}
