package broker

import "errors"

// ErrFatal wraps an error that must NOT be retried — typically a
// domain-level "this will never succeed" signal (malformed payload,
// business invariant violation). Consumers detect the marker via
// IsFatal and route the delivery to the DLQ on the first failure
// rather than burning through the whole retry budget.
//
// Usage:
//
//	return fmt.Errorf("validate order: %w", broker.Fatal(err))
//
// Callers that would unconditionally retry on any error keep their
// existing behaviour by default; only opt-in wrapping triggers DLQ.
type fatalMarker struct{ inner error }

func (f fatalMarker) Error() string { return f.inner.Error() }
func (f fatalMarker) Unwrap() error { return f.inner }

// Fatal marks an error as non-retriable. Passing nil returns nil so
// call sites can wrap unconditionally without a nil-check.
func Fatal(err error) error {
	if err == nil {
		return nil
	}
	return fatalMarker{inner: err}
}

// IsFatal reports whether err (or any error it wraps) has been marked
// as non-retriable via Fatal.
func IsFatal(err error) bool {
	var f fatalMarker
	return errors.As(err, &f)
}
