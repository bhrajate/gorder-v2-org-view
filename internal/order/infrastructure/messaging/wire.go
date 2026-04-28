package messaging

import (
	"encoding/json"
	"fmt"

	domain "github.com/Nicknamezz00/gorder-v2/order/domain/order"
)

// orderCreatedPayload is the wire format for the order.created event.
// Kept here (not in the domain package) because wire formats are an
// infrastructure concern — domain.Order can evolve independently from
// the schema other services consume. If you change this struct, update
// the mirror type in internal/payment/infrastructure/messaging.
type orderCreatedPayload struct {
	ID          string          `json:"ID"`
	CustomerID  string          `json:"CustomerID"`
	Status      string          `json:"Status"`
	PaymentLink string          `json:"PaymentLink"`
	Items       []orderItemWire `json:"Items"`
}

type orderItemWire struct {
	ID       string `json:"ID"`
	Name     string `json:"Name"`
	Quantity int32  `json:"Quantity"`
	PriceID  string `json:"PriceID"`
}

// EncodeOrderCreated serialises the domain Order into the wire payload
// used both by the legacy direct-publish path and by the outbox relay.
// Exported because the application layer needs to call it when it
// records a domain event on the aggregate so the outbox row already
// has the final bytes — no re-encoding in the relay.
func EncodeOrderCreated(o *domain.Order) ([]byte, error) {
	if o == nil {
		return nil, fmt.Errorf("nil order")
	}
	items := make([]orderItemWire, 0, len(o.Items))
	for _, it := range o.Items {
		items = append(items, orderItemWire{
			ID:       it.ID,
			Name:     it.Name,
			Quantity: it.Quantity,
			PriceID:  it.PriceID,
		})
	}
	return json.Marshal(orderCreatedPayload{
		ID:          o.ID,
		CustomerID:  o.CustomerID,
		Status:      string(o.Status),
		PaymentLink: o.PaymentLink,
		Items:       items,
	})
}
