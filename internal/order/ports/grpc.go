package ports

import (
	"context"

	"github.com/Nicknamezz00/gorder-v2/common/genproto/orderpb"
	"github.com/Nicknamezz00/gorder-v2/order/app"
	"github.com/Nicknamezz00/gorder-v2/order/app/command"
	"github.com/Nicknamezz00/gorder-v2/order/app/query"
	domain "github.com/Nicknamezz00/gorder-v2/order/domain/order"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

// GRPCServer is the inbound gRPC adapter for the order service. It maps
// proto messages to application commands/queries and translates errors to
// gRPC status codes — no business logic lives here.
type GRPCServer struct {
	orderpb.UnimplementedOrderServiceServer
	app app.Application
}

func NewGRPCServer(app app.Application) *GRPCServer {
	return &GRPCServer{app: app}
}

func (g *GRPCServer) CreateOrder(ctx context.Context, req *orderpb.CreateOrderRequest) (*emptypb.Empty, error) {
	_, err := g.app.Commands.CreateOrder.Handle(ctx, command.CreateOrder{
		CustomerID: req.CustomerID,
		Items:      protoSpecsToDomain(req.Items),
	})
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	return &emptypb.Empty{}, nil
}

func (g *GRPCServer) GetOrder(ctx context.Context, req *orderpb.GetOrderRequest) (*orderpb.Order, error) {
	o, err := g.app.Queries.GetCustomerOrder.Handle(ctx, query.GetCustomerOrder{
		CustomerID: req.CustomerID,
		OrderID:    req.OrderID,
	})
	if err != nil {
		if _, ok := err.(domain.NotFoundError); ok {
			return nil, status.Error(codes.NotFound, err.Error())
		}
		return nil, status.Error(codes.Internal, err.Error())
	}
	return orderToProto(o), nil
}

func (g *GRPCServer) UpdateOrder(ctx context.Context, req *orderpb.Order) (*emptypb.Empty, error) {
	order, err := domain.NewOrder(
		req.ID,
		req.CustomerID,
		domain.Status(req.Status),
		req.PaymentLink,
		protoItemsToDomain(req.Items),
	)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	_, err = g.app.Commands.UpdateOrder.Handle(ctx, command.UpdateOrder{
		Order: order,
		UpdateFn: func(_ context.Context, o *domain.Order) (*domain.Order, error) {
			return o, nil
		},
	})
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	return &emptypb.Empty{}, nil
}

func protoSpecsToDomain(items []*orderpb.ItemWithQuantity) []*domain.ItemSpec {
	out := make([]*domain.ItemSpec, 0, len(items))
	for _, it := range items {
		out = append(out, &domain.ItemSpec{
			ID:       it.ID,
			Quantity: it.Quantity,
		})
	}
	return out
}

func protoItemsToDomain(items []*orderpb.Item) []*domain.Item {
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

func orderToProto(o *domain.Order) *orderpb.Order {
	items := make([]*orderpb.Item, 0, len(o.Items))
	for _, it := range o.Items {
		items = append(items, &orderpb.Item{
			ID:       it.ID,
			Name:     it.Name,
			Quantity: it.Quantity,
			PriceID:  it.PriceID,
		})
	}
	return &orderpb.Order{
		ID:          o.ID,
		CustomerID:  o.CustomerID,
		Status:      o.Status.String(),
		Items:       items,
		PaymentLink: o.PaymentLink,
	}
}
