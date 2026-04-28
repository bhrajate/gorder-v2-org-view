package processor

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/Nicknamezz00/gorder-v2/common/tracing"
	appports "github.com/Nicknamezz00/gorder-v2/payment/app/ports"
	"github.com/Nicknamezz00/gorder-v2/payment/domain/payment"
	"github.com/stripe/stripe-go/v79"
	"github.com/stripe/stripe-go/v79/checkout/session"
)

// StripeConfig carries the runtime parameters for the Stripe adapter.
// The composition root (main) reads viper once and fills this struct;
// the adapter itself never reaches into global config.
type StripeConfig struct {
	APIKey     string
	SuccessURL string // printf template with two %s placeholders: (customer_id, order_id)
}

type Stripe struct {
	cfg StripeConfig
}

func NewStripe(cfg StripeConfig) *Stripe {
	if cfg.APIKey == "" {
		panic("empty stripe api key")
	}
	if cfg.SuccessURL == "" {
		panic("empty stripe success url template")
	}
	stripe.Key = cfg.APIKey
	return &Stripe{cfg: cfg}
}

var _ appports.PaymentGateway = (*Stripe)(nil)

func (s *Stripe) CreatePaymentLink(ctx context.Context, order *payment.Order) (string, error) {
	ctx, span := tracing.Start(ctx, "stripe.create_payment_link")
	defer span.End()
	_ = ctx

	items := make([]*stripe.CheckoutSessionLineItemParams, 0, len(order.Items))
	for _, item := range order.Items {
		items = append(items, &stripe.CheckoutSessionLineItemParams{
			Price:    stripe.String(item.PriceID),
			Quantity: stripe.Int64(int64(item.Quantity)),
		})
	}

	marshalledItems, err := json.Marshal(order.Items)
	if err != nil {
		return "", fmt.Errorf("marshal items: %w", err)
	}
	metadata := map[string]string{
		"orderID":     order.ID,
		"customerID":  order.CustomerID,
		"status":      order.Status,
		"items":       string(marshalledItems),
		"paymentLink": order.PaymentLink,
	}
	params := &stripe.CheckoutSessionParams{
		Metadata:   metadata,
		LineItems:  items,
		Mode:       stripe.String(string(stripe.CheckoutSessionModePayment)),
		SuccessURL: stripe.String(fmt.Sprintf(s.cfg.SuccessURL, order.CustomerID, order.ID)),
	}
	result, err := session.New(params)
	if err != nil {
		return "", err
	}
	return result.URL, nil
}
