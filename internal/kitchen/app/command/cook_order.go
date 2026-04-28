package command

import (
	"context"
	"time"

	"github.com/Nicknamezz00/gorder-v2/kitchen/app/ports"
	"github.com/Nicknamezz00/gorder-v2/kitchen/domain/kitchen"
	"github.com/sirupsen/logrus"
)

// CookOrder is the kitchen's single write-side use case.
type CookOrder struct {
	Order *kitchen.Order
}

// Handler cooks a paid order and notifies the order service it is ready.
// "Cooking" is simulated with a sleep — real kitchens would probably
// involve a ticket display system; behaviour is abstracted behind Cooker.
type Handler struct {
	cook   Cooker
	orders ports.OrderService
}

// Cooker is a seam for testing: production uses a time.Sleep based cook
// but tests can supply a no-op.
type Cooker interface {
	Cook(ctx context.Context, order *kitchen.Order) error
}

// SleepCooker is the default implementation used in main. It models a
// cooking delay so we can observe span timings end-to-end.
type SleepCooker struct {
	Duration time.Duration
}

func (s SleepCooker) Cook(ctx context.Context, order *kitchen.Order) error {
	logrus.WithField("order_id", order.ID).Infof("cooking order for %s", s.Duration)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(s.Duration):
	}
	logrus.WithField("order_id", order.ID).Info("order cooked")
	return nil
}

func NewHandler(cook Cooker, orders ports.OrderService) *Handler {
	if cook == nil {
		panic("nil cooker")
	}
	if orders == nil {
		panic("nil order service")
	}
	return &Handler{cook: cook, orders: orders}
}

func (h *Handler) Handle(ctx context.Context, cmd CookOrder) error {
	if cmd.Order == nil {
		return kitchen.ErrOrderNotPaid // defensive: no order at all is effectively "not paid"
	}
	if cmd.Order.Status != kitchen.StatusPaid {
		return kitchen.ErrOrderNotPaid
	}
	if err := h.cook.Cook(ctx, cmd.Order); err != nil {
		return err
	}
	ready := *cmd.Order
	ready.Status = kitchen.StatusReady
	return h.orders.MarkOrderReady(ctx, &ready)
}
