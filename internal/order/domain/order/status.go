package order

// Status represents the lifecycle state of an Order.
// It is a domain concept and is intentionally decoupled from any payment
// provider specific enum (such as Stripe's CheckoutSessionPaymentStatus).
// Infrastructure adapters translate provider-specific values into Status.
type Status string

const (
	StatusPending Status = "pending"
	StatusPaid    Status = "paid"
	StatusFailed  Status = "failed"
)

func (s Status) String() string { return string(s) }

func (s Status) Valid() bool {
	switch s {
	case StatusPending, StatusPaid, StatusFailed:
		return true
	}
	return false
}
