package order

import (
	"time"

	"github.com/google/uuid"
)

// EventType enumerates the domain events the order aggregate can emit.
// New event types must be added here — ad-hoc strings break the
// infrastructure mapping (broker queue, outbox relay).
type EventType string

const (
	EventOrderCreated EventType = "order.created"
)

// Event is the value object handed to the infrastructure layer so it
// can persist the event alongside the aggregate (Transactional Outbox
// pattern) and relay it to the broker later.
//
// The payload is opaque bytes rather than a Go struct so that the
// domain doesn't know what wire format downstream consumers expect —
// infrastructure adapters produce the encoding (JSON today, maybe
// protobuf tomorrow).
type Event struct {
	ID          string    // globally unique event id (uuid)
	AggregateID string    // order id this event pertains to
	Type        EventType // e.g. order.created
	Payload     []byte    // serialised form; opaque to domain
	OccurredAt  time.Time
}

// NewEvent fills the boilerplate fields (fresh uuid, current time)
// leaving the caller to supply the domain-meaningful bits. Kept on the
// domain so construction stays ubiquitous.
func NewEvent(aggregateID string, t EventType, payload []byte) Event {
	return Event{
		ID:          uuid.NewString(),
		AggregateID: aggregateID,
		Type:        t,
		Payload:     payload,
		OccurredAt:  time.Now().UTC(),
	}
}
