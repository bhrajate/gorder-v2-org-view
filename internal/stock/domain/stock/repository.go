package stock

import "context"

// Repository abstracts stock persistence.
//
// GetStock returns current on-hand quantities for the given product ids.
// Missing ids are absent from the result (quantity=0) so shortfall
// analysis in CheckIfItemsInStock stays expressible in one pass.
//
// GetItems returns the catalogue view (name/priceID/quantity). Adapters
// that don't yet support this operation should return ErrNotImplemented
// rather than panicking.
//
// UpdateStock runs inside a repository-managed transaction. updateFn
// observes current persisted quantities (existing) alongside the caller's
// desired delta (requested) and returns the new state to persist.
// Implementations own the locking strategy (optimistic / pessimistic).
type Repository interface {
	GetItems(ctx context.Context, ids []string) ([]*Item, error)
	GetStock(ctx context.Context, ids []string) ([]*ItemSpec, error)
	UpdateStock(
		ctx context.Context,
		data []*ItemSpec,
		updateFn func(ctx context.Context, existing []*ItemSpec, requested []*ItemSpec) ([]*ItemSpec, error),
	) error
}
