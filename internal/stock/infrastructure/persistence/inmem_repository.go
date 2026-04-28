package persistence

import (
	"context"
	"sync"

	"github.com/Nicknamezz00/gorder-v2/stock/domain/stock"
)

// InMemoryRepository is a stock.Repository for unit tests and local
// smoke runs. It is safe for concurrent use. It is intentionally not
// exported as the default — production runs against MySQL — but is
// convenient to substitute when MYSQL is unreachable.
type InMemoryRepository struct {
	mu    sync.RWMutex
	items map[string]*stock.Item
}

// Seed returns a repository prepopulated with a few catalogue items.
// Callers may mutate the map via the constructor Options below if they
// need specific fixtures.
func Seed() *InMemoryRepository {
	return &InMemoryRepository{items: map[string]*stock.Item{
		"item1": {ID: "item1", Name: "stub item 1", Quantity: 10000, PriceID: "price_stub1"},
		"item2": {ID: "item2", Name: "stub item 2", Quantity: 10000, PriceID: "price_stub2"},
		"item3": {ID: "item3", Name: "stub item 3", Quantity: 10000, PriceID: "price_stub3"},
	}}
}

var _ stock.Repository = (*InMemoryRepository)(nil)

func (m *InMemoryRepository) GetItems(_ context.Context, ids []string) ([]*stock.Item, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*stock.Item, 0, len(ids))
	var missing []string
	for _, id := range ids {
		if it, ok := m.items[id]; ok {
			out = append(out, it)
		} else {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		return out, stock.NotFoundError{Missing: missing}
	}
	return out, nil
}

func (m *InMemoryRepository) GetStock(_ context.Context, ids []string) ([]*stock.ItemSpec, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*stock.ItemSpec, 0, len(ids))
	for _, id := range ids {
		if it, ok := m.items[id]; ok {
			out = append(out, &stock.ItemSpec{ID: it.ID, Quantity: it.Quantity})
		}
	}
	return out, nil
}

func (m *InMemoryRepository) UpdateStock(
	ctx context.Context,
	data []*stock.ItemSpec,
	updateFn func(ctx context.Context, existing []*stock.ItemSpec, requested []*stock.ItemSpec) ([]*stock.ItemSpec, error),
) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	existing := make([]*stock.ItemSpec, 0, len(data))
	for _, d := range data {
		if it, ok := m.items[d.ID]; ok {
			existing = append(existing, &stock.ItemSpec{ID: it.ID, Quantity: it.Quantity})
		}
	}
	updated, err := updateFn(ctx, existing, data)
	if err != nil {
		return err
	}
	for _, u := range updated {
		if it, ok := m.items[u.ID]; ok {
			it.Quantity = u.Quantity
		}
	}
	return nil
}
