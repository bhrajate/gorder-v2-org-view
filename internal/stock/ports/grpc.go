package ports

import (
	"context"

	"github.com/Nicknamezz00/gorder-v2/common/genproto/orderpb"
	"github.com/Nicknamezz00/gorder-v2/common/genproto/stockpb"
	"github.com/Nicknamezz00/gorder-v2/common/tracing"
	"github.com/Nicknamezz00/gorder-v2/stock/app"
	"github.com/Nicknamezz00/gorder-v2/stock/app/query"
	"github.com/Nicknamezz00/gorder-v2/stock/domain/stock"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// GRPCServer is the inbound gRPC adapter. It performs protocol translation
// between stockpb and the stock domain model; all business rules stay in
// the application query handlers.
type GRPCServer struct {
	stockpb.UnimplementedStockServiceServer
	app app.Application
}

func NewGRPCServer(app app.Application) *GRPCServer {
	return &GRPCServer{app: app}
}

func (g *GRPCServer) GetItems(ctx context.Context, req *stockpb.GetItemsRequest) (*stockpb.GetItemsResponse, error) {
	ctx, span := tracing.Start(ctx, "GetItems")
	defer span.End()

	items, err := g.app.Queries.GetItems.Handle(ctx, query.GetItems{ItemIDs: req.ItemIDs})
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	return &stockpb.GetItemsResponse{Items: itemsToProto(items)}, nil
}

func (g *GRPCServer) CheckIfItemsInStock(ctx context.Context, req *stockpb.CheckIfItemsInStockRequest) (*stockpb.CheckIfItemsInStockResponse, error) {
	ctx, span := tracing.Start(ctx, "CheckIfItemsInStock")
	defer span.End()

	specs := make([]*stock.ItemSpec, 0, len(req.Items))
	for _, p := range req.Items {
		specs = append(specs, &stock.ItemSpec{ID: p.ID, Quantity: p.Quantity})
	}
	items, err := g.app.Queries.CheckIfItemsInStock.Handle(ctx, query.CheckIfItemsInStock{Items: specs})
	if err != nil {
		// Map domain-level shortage errors to a distinct gRPC code so
		// clients can distinguish insufficient stock from infra errors.
		if _, ok := err.(stock.ExceedStockError); ok {
			return nil, status.Error(codes.FailedPrecondition, err.Error())
		}
		return nil, status.Error(codes.Internal, err.Error())
	}
	return &stockpb.CheckIfItemsInStockResponse{
		InStock: 1,
		Items:   itemsToProto(items),
	}, nil
}

func itemsToProto(items []*stock.Item) []*orderpb.Item {
	out := make([]*orderpb.Item, 0, len(items))
	for _, it := range items {
		out = append(out, &orderpb.Item{
			ID:       it.ID,
			Name:     it.Name,
			Quantity: it.Quantity,
			PriceID:  it.PriceID,
		})
	}
	return out
}
