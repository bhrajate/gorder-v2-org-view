package command

import (
	"context"

	"github.com/Nicknamezz00/gorder-v2/common/decorator"
	"github.com/Nicknamezz00/gorder-v2/payment/app/ports"
	"github.com/Nicknamezz00/gorder-v2/payment/domain/payment"
	"github.com/pkg/errors"
	"github.com/sirupsen/logrus"
)

// CreatePayment is the write-side use case triggered when an Order is
// created upstream: we generate a payment link and tell the order service
// to persist it.
type CreatePayment struct {
	Order *payment.Order
}

type CreatePaymentHandler decorator.CommandHandler[CreatePayment, string]

type createPaymentHandler struct {
	gateway ports.PaymentGateway
	orders  ports.OrderService
}

func NewCreatePaymentHandler(
	gateway ports.PaymentGateway,
	orders ports.OrderService,
	logger *logrus.Entry,
	metricClient decorator.MetricsClient,
) CreatePaymentHandler {
	if gateway == nil {
		panic("nil payment gateway")
	}
	if orders == nil {
		panic("nil order service")
	}
	return decorator.ApplyCommandDecorators[CreatePayment, string](
		createPaymentHandler{gateway: gateway, orders: orders},
		logger,
		metricClient,
	)
}

func (c createPaymentHandler) Handle(ctx context.Context, cmd CreatePayment) (string, error) {
	if cmd.Order == nil {
		return "", errors.New("nil order")
	}
	link, err := c.gateway.CreatePaymentLink(ctx, cmd.Order)
	if err != nil {
		return "", errors.Wrap(err, "create payment link")
	}

	updated := *cmd.Order
	updated.Status = payment.StatusWaiting.String()
	updated.PaymentLink = link

	if err := c.orders.UpdateOrder(ctx, &updated); err != nil {
		return "", errors.Wrap(err, "update order with payment link")
	}
	return link, nil
}
