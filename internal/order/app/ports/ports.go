// Package ports declares the outbound interfaces the application layer
// depends on. Concrete implementations live in internal/order/infrastructure.
//
// Keeping these interfaces in the application layer (rather than the domain
// layer) follows the hexagonal convention: the domain is unaware of any
// protocol or delivery concern, and the application orchestrates interactions
// through well-typed contracts.
package ports

import (
	"context"

	domain "github.com/Nicknamezz00/gorder-v2/order/domain/order"
)

// StockService is the port through which the order application checks
// availability and obtains the priced Item list from the stock bounded
// context. It is implemented by a gRPC adapter today; swapping to HTTP,
// an in-memory fake or a saga participant would not require application
// changes.
type StockService interface {
	CheckIfItemsInStock(ctx context.Context, items []*domain.ItemSpec) ([]*domain.Item, error)
	GetItems(ctx context.Context, itemIDs []string) ([]*domain.Item, error)
}

// EventPublisher is the port through which the order application emits
// domain events. Implementations are responsible for serialisation,
// delivery guarantees and tracing propagation.
type EventPublisher interface {
	PublishOrderCreated(ctx context.Context, order *domain.Order) error
}
