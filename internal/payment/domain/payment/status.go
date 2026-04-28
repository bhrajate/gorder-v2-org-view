package payment

// Status is the payment lifecycle state. Keeping this as a domain enum
// (rather than importing Stripe's enum) means we can swap processors
// without touching business code.
type Status string

const (
	StatusWaiting Status = "waiting_for_payment"
	StatusPaid    Status = "paid"
	StatusFailed  Status = "failed"
)

func (s Status) String() string { return string(s) }
