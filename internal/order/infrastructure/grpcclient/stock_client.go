// Package grpcclient bridges the order application's outbound ports to
// the gRPC clients generated for peer services (stock, etc.).
package grpcclient

import (
	"context"
	"errors"
	"time"

	"github.com/Nicknamezz00/gorder-v2/common/genproto/orderpb"
	"github.com/Nicknamezz00/gorder-v2/common/genproto/stockpb"
	"github.com/Nicknamezz00/gorder-v2/common/resilience"
	appports "github.com/Nicknamezz00/gorder-v2/order/app/ports"
	domain "github.com/Nicknamezz00/gorder-v2/order/domain/order"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// StockClient is an outbound adapter that implements appports.StockService
// by calling the stock service over gRPC. It wraps each call in a
// timeout + retry + circuit-breaker pipeline so a flaky stock pod does
// not cascade into order outages.
//
// The resilience policy is intentionally per-client (not global): if a
// future service needs different thresholds we add another adapter
// rather than parameterising a shared singleton.
type StockClient struct {
	rpc     stockpb.StockServiceClient
	breaker *resilience.CircuitBreaker
	retry   resilience.RetryPolicy
	timeout time.Duration
}

func NewStockClient(rpc stockpb.StockServiceClient) *StockClient {
	if rpc == nil {
		panic("nil stock gRPC client")
	}
	return &StockClient{
		rpc:     rpc,
		breaker: resilience.NewCircuitBreaker("stock", 5, 10*time.Second),
		retry: resilience.RetryPolicy{
			MaxAttempts: 3,
			BaseDelay:   100 * time.Millisecond,
			MaxDelay:    2 * time.Second,
			// Only retry transient failures. Client-side 4xx-ish gRPC
			// codes (InvalidArgument, NotFound, FailedPrecondition) are
			// guaranteed to fail again — retrying them just delays the
			// inevitable error reply to the caller.
			RetryIf: retriableGRPC,
		},
		// 3s per attempt * 3 attempts + jittered backoff ≈ <10s worst
		// case, comfortably inside the HTTP request timeout and below
		// consul's instance check interval.
		timeout: 3 * time.Second,
	}
}

// retriableGRPC classifies a gRPC error as worth retrying. Codes that
// reflect a client bug (InvalidArgument) or a deterministic
// business-layer verdict (FailedPrecondition, NotFound) are excluded
// because a retry cannot change the answer.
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

// Ensure interface conformance at compile time.
var _ appports.StockService = (*StockClient)(nil)

func (s *StockClient) CheckIfItemsInStock(ctx context.Context, items []*domain.ItemSpec) ([]*domain.Item, error) {
	if items == nil {
		return nil, errors.New("nil items")
	}
	req := &stockpb.CheckIfItemsInStockRequest{Items: toProtoSpecs(items)}
	var resp *stockpb.CheckIfItemsInStockResponse
	err := resilience.Call(ctx, s.breaker, &s.retry, s.timeout, func(ctx context.Context) error {
		r, callErr := s.rpc.CheckIfItemsInStock(ctx, req)
		if callErr != nil {
			return callErr
		}
		resp = r
		return nil
	})
	if err != nil {
		return nil, err
	}
	return fromProtoItems(resp.Items), nil
}

func (s *StockClient) GetItems(ctx context.Context, itemIDs []string) ([]*domain.Item, error) {
	var resp *stockpb.GetItemsResponse
	err := resilience.Call(ctx, s.breaker, &s.retry, s.timeout, func(ctx context.Context) error {
		r, callErr := s.rpc.GetItems(ctx, &stockpb.GetItemsRequest{ItemIDs: itemIDs})
		if callErr != nil {
			return callErr
		}
		resp = r
		return nil
	})
	if err != nil {
		return nil, err
	}
	return fromProtoItems(resp.Items), nil
}

func toProtoSpecs(items []*domain.ItemSpec) []*orderpb.ItemWithQuantity {
	out := make([]*orderpb.ItemWithQuantity, 0, len(items))
	for _, it := range items {
		out = append(out, &orderpb.ItemWithQuantity{
			ID:       it.ID,
			Quantity: it.Quantity,
		})
	}
	return out
}

func fromProtoItems(items []*orderpb.Item) []*domain.Item {
	out := make([]*domain.Item, 0, len(items))
	for _, it := range items {
		out = append(out, &domain.Item{
			ID:       it.ID,
			Name:     it.Name,
			Quantity: it.Quantity,
			PriceID:  it.PriceID,
		})
	}
	return out
}
