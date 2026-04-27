package persistence

import (
	"context"
	"strconv"
	"sync"
	"time"

	domain "github.com/Nicknamezz00/gorder-v2/order/domain/order"
)

type InMemoryOrderRepository struct {
	mu    sync.RWMutex
	store map[string]*domain.Order
}

func NewInMemoryOrderRepository() *InMemoryOrderRepository {
	return &InMemoryOrderRepository{store: make(map[string]*domain.Order)}
}

func (m *InMemoryOrderRepository) Create(_ context.Context, order *domain.Order) (*domain.Order, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	newOrder := *order
	if newOrder.ID == "" {
		newOrder.ID = strconv.FormatInt(time.Now().UnixNano(), 10)
	}
	m.store[newOrder.ID] = &newOrder
	return &newOrder, nil
}

func (m *InMemoryOrderRepository) Get(_ context.Context, id, customerID string) (*domain.Order, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if o, ok := m.store[id]; ok && o.CustomerID == customerID {
		return o, nil
	}
	return nil, domain.NotFoundError{OrderID: id}
}

func (m *InMemoryOrderRepository) Update(
	ctx context.Context,
	order *domain.Order,
	updateFn func(context.Context, *domain.Order) (*domain.Order, error),
) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	existing, ok := m.store[order.ID]
	if !ok || existing.CustomerID != order.CustomerID {
		return domain.NotFoundError{OrderID: order.ID}
	}
	updated, err := updateFn(ctx, order)
	if err != nil {
		return err
	}
	m.store[order.ID] = updated
	return nil
}
