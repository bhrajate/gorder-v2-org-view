// Package grpcclient bridges the order application's outbound ports to
// the gRPC clients generated for peer services (stock, etc.).
package grpcclient

import (
	"context"
	"errors"

	"github.com/Nicknamezz00/gorder-v2/common/genproto/orderpb"
	"github.com/Nicknamezz00/gorder-v2/common/genproto/stockpb"
	appports "github.com/Nicknamezz00/gorder-v2/order/app/ports"
	domain "github.com/Nicknamezz00/gorder-v2/order/domain/order"
)

// StockClient is an outbound adapter that implements appports.StockService
// by calling the stock service over gRPC. It is intentionally thin:
// protocol translation only, no business rules.
type StockClient struct {
	rpc stockpb.StockServiceClient
}

func NewStockClient(rpc stockpb.StockServiceClient) *StockClient {
	if rpc == nil {
		panic("nil stock gRPC client")
	}
	return &StockClient{rpc: rpc}
}

// Ensure interface conformance at compile time.
var _ appports.StockService = (*StockClient)(nil)

func (s *StockClient) CheckIfItemsInStock(ctx context.Context, items []*domain.ItemSpec) ([]*domain.Item, error) {
	if items == nil {
		return nil, errors.New("nil items")
	}
	req := &stockpb.CheckIfItemsInStockRequest{Items: toProtoSpecs(items)}
	resp, err := s.rpc.CheckIfItemsInStock(ctx, req)
	if err != nil {
		return nil, err
	}
	return fromProtoItems(resp.Items), nil
}

func (s *StockClient) GetItems(ctx context.Context, itemIDs []string) ([]*domain.Item, error) {
	resp, err := s.rpc.GetItems(ctx, &stockpb.GetItemsRequest{ItemIDs: itemIDs})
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
