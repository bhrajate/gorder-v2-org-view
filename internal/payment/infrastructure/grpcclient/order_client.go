// Package grpcclient bridges the payment application's OrderService port
// to the gRPC client generated for the order service.
package grpcclient

import (
	"context"
	"errors"
	"time"

	"github.com/Nicknamezz00/gorder-v2/common/genproto/orderpb"
	"github.com/Nicknamezz00/gorder-v2/common/resilience"
	"github.com/Nicknamezz00/gorder-v2/common/tracing"
	appports "github.com/Nicknamezz00/gorder-v2/payment/app/ports"
	"github.com/Nicknamezz00/gorder-v2/payment/domain/payment"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// OrderClient calls the order service with the same timeout + retry +
// breaker pattern as the order→stock client so a slow order instance
// does not pin payment consumer goroutines.
type OrderClient struct {
	rpc     orderpb.OrderServiceClient
	breaker *resilience.CircuitBreaker
	retry   resilience.RetryPolicy
	timeout time.Duration
}

func NewOrderClient(rpc orderpb.OrderServiceClient) *OrderClient {
	if rpc == nil {
		panic("nil order gRPC client")
	}
	return &OrderClient{
		rpc:     rpc,
		breaker: resilience.NewCircuitBreaker("order", 5, 10*time.Second),
		retry: resilience.RetryPolicy{
			MaxAttempts: 3,
			BaseDelay:   100 * time.Millisecond,
			MaxDelay:    2 * time.Second,
			RetryIf:     retriableGRPC,
		},
		timeout: 3 * time.Second,
	}
}

func retriableGRPC(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	switch status.Code(err) {
	case codes.Unavailable, codes.DeadlineExceeded, codes.ResourceExhausted, codes.Aborted, codes.Internal:
		return true
	default:
		return false
	}
}

var _ appports.OrderService = (*OrderClient)(nil)

func (o *OrderClient) UpdateOrder(ctx context.Context, order *payment.Order) error {
	ctx, span := tracing.Start(ctx, "order_grpc.update_order")
	defer span.End()

	items := make([]*orderpb.Item, 0, len(order.Items))
	for _, it := range order.Items {
		items = append(items, &orderpb.Item{
			ID:       it.ID,
			Name:     it.Name,
			Quantity: it.Quantity,
			PriceID:  it.PriceID,
		})
	}
	req := &orderpb.Order{
		ID:          order.ID,
		CustomerID:  order.CustomerID,
		Status:      order.Status,
		PaymentLink: order.PaymentLink,
		Items:       items,
	}
	err := resilience.Call(ctx, o.breaker, &o.retry, o.timeout, func(ctx context.Context) error {
		_, callErr := o.rpc.UpdateOrder(ctx, req)
		return callErr
	})
	if err != nil {
		return status.Convert(err).Err()
	}
	return nil
}
