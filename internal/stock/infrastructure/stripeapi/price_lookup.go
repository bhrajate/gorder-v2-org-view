// Package stripeapi implements the PriceLookup port using Stripe's API.
package stripeapi

import (
	"context"

	appports "github.com/Nicknamezz00/gorder-v2/stock/app/ports"
	"github.com/stripe/stripe-go/v79"
	"github.com/stripe/stripe-go/v79/product"
)

// PriceLookup reads a product's default price id from Stripe.
// Configuration (API key) is supplied by the composition root, not read
// from viper at construction time, so this adapter is composable and
// testable.
type PriceLookup struct {
	apiKey string
}

func NewPriceLookup(apiKey string) *PriceLookup {
	if apiKey == "" {
		panic("empty stripe api key")
	}
	return &PriceLookup{apiKey: apiKey}
}

var _ appports.PriceLookup = (*PriceLookup)(nil)

func (s *PriceLookup) GetPriceByProductID(_ context.Context, pid string) (string, error) {
	stripe.Key = s.apiKey
	result, err := product.Get(pid, &stripe.ProductParams{})
	if err != nil {
		return "", err
	}
	if result.DefaultPrice == nil {
		return "", nil
	}
	return result.DefaultPrice.ID, nil
}
