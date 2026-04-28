// Package ports holds the inbound adapters for the payment bounded
// context. Today the only inbound surface is an HTTP endpoint that Stripe
// hits with webhook events — no gRPC server is exposed.
package ports

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/Nicknamezz00/gorder-v2/payment/app/ports"
	"github.com/Nicknamezz00/gorder-v2/payment/domain/payment"
	"github.com/gin-gonic/gin"
	"github.com/sirupsen/logrus"
	"github.com/stripe/stripe-go/v79"
	"github.com/stripe/stripe-go/v79/webhook"
)

// StripeWebhookConfig configures the inbound webhook handler.
type StripeWebhookConfig struct {
	// EndpointSecret is Stripe's "whsec_..." secret used to verify
	// payload signatures. Must not be empty in production.
	EndpointSecret string
	// MaxBodyBytes bounds webhook payload size to protect against OOM
	// attacks. Defaults to 64 KiB when zero.
	MaxBodyBytes int64
}

// WebhookHandler verifies a Stripe webhook signature, translates the event
// into the payment domain, and forwards "checkout completed + paid" events
// to the outbound EventPublisher. It is *not* a business component — all
// business rules should live in application handlers.
type WebhookHandler struct {
	cfg       StripeWebhookConfig
	publisher ports.EventPublisher
}

func NewWebhookHandler(cfg StripeWebhookConfig, publisher ports.EventPublisher) *WebhookHandler {
	if publisher == nil {
		panic("nil event publisher")
	}
	if cfg.MaxBodyBytes <= 0 {
		cfg.MaxBodyBytes = 64 * 1024
	}
	return &WebhookHandler{cfg: cfg, publisher: publisher}
}

func (h *WebhookHandler) RegisterRoutes(r *gin.Engine) {
	// Stripe CLI forwarding example:
	//   stripe listen --forward-to localhost:8284/api/webhook
	r.POST("/api/webhook", h.handle)
}

func (h *WebhookHandler) handle(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, h.cfg.MaxBodyBytes)
	payload, err := io.ReadAll(c.Request.Body)
	if err != nil {
		logrus.WithError(err).Warn("stripe webhook: read body failed")
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": err.Error()})
		return
	}
	event, err := webhook.ConstructEvent(payload, c.Request.Header.Get("Stripe-Signature"), h.cfg.EndpointSecret)
	if err != nil {
		logrus.WithError(err).Warn("stripe webhook: verify signature failed")
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	if event.Type != stripe.EventTypeCheckoutSessionCompleted {
		c.JSON(http.StatusOK, gin.H{"status": "ignored"})
		return
	}

	var session stripe.CheckoutSession
	if err := json.Unmarshal(event.Data.Raw, &session); err != nil {
		logrus.WithError(err).Warn("stripe webhook: unmarshal session failed")
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if session.PaymentStatus != stripe.CheckoutSessionPaymentStatusPaid {
		c.JSON(http.StatusOK, gin.H{"status": "not_paid"})
		return
	}

	order, err := sessionToOrder(session)
	if err != nil {
		logrus.WithError(err).Warn("stripe webhook: map session to order failed")
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	// Use the request context so the inbound trace continues through the
	// outbound publish; don't substitute context.Background.
	if err := h.publisher.PublishOrderPaid(c.Request.Context(), order); err != nil {
		logrus.WithError(err).Error("publish order.paid failed")
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

// sessionToOrder translates Stripe's checkout session metadata back into
// a payment.Order. The upstream payment link publisher populates this
// metadata; keep the two in sync if you change either side.
func sessionToOrder(s stripe.CheckoutSession) (*payment.Order, error) {
	md := s.Metadata
	if md == nil {
		return nil, fmt.Errorf("checkout session %s has no metadata", s.ID)
	}
	orderID := md["orderID"]
	customerID := md["customerID"]
	if orderID == "" || customerID == "" {
		return nil, fmt.Errorf("checkout session %s missing required metadata", s.ID)
	}

	var rawItems []struct {
		ID       string `json:"ID"`
		Name     string `json:"Name"`
		Quantity int32  `json:"Quantity"`
		PriceID  string `json:"PriceID"`
	}
	if raw := md["items"]; raw != "" {
		if err := json.Unmarshal([]byte(raw), &rawItems); err != nil {
			return nil, fmt.Errorf("unmarshal items metadata: %w", err)
		}
	}
	items := make([]payment.Item, 0, len(rawItems))
	for _, it := range rawItems {
		items = append(items, payment.Item{
			ID:       it.ID,
			Name:     it.Name,
			Quantity: it.Quantity,
			PriceID:  it.PriceID,
		})
	}
	return &payment.Order{
		ID:          orderID,
		CustomerID:  customerID,
		Status:      payment.StatusPaid.String(),
		PaymentLink: md["paymentLink"],
		Items:       items,
	}, nil
}

// Silences "import is only used in docstring/context" flags in some tools.
var _ = context.Background
