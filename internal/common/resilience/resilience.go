// Package resilience provides tiny implementations of the three
// outbound-call patterns we want in Phase 4: timeouts, retries and a
// circuit breaker. The API is intentionally standard-library-only so
// we do not add another dependency to four services at once; for
// production hardening this can be swapped for sony/gobreaker or
// avast/retry-go without touching call sites.
//
// Ordering: when composing the three, the natural nesting is
//
//	breaker( retry( timeout( op ) ) )
//
// — the breaker sees each retry as a single call, the retry loop
// refreshes the timeout for each attempt, and the timeout bounds the
// underlying op. The Call helper below applies exactly that nesting.
package resilience

import (
	"context"
	"errors"
	"math/rand/v2"
	"sync"
	"time"
)

// Operation is the unit of work. It must respect its context —
// returning promptly on ctx.Err() — or retries and timeouts do not
// behave as advertised.
type Operation func(ctx context.Context) error

// RetryPolicy describes an exponential backoff with jitter.
// MaxAttempts includes the first try (so 3 means "try, wait, try,
// wait, try"). Zero means "no retries".
type RetryPolicy struct {
	MaxAttempts int
	BaseDelay   time.Duration
	MaxDelay    time.Duration
	// RetryIf returns true when err is worth retrying. Default: always
	// retry except on context cancellation, because the caller already
	// decided to give up in that case.
	RetryIf func(err error) bool
}

// Sleep blocks for delay or until ctx is done, whichever is sooner.
// Used by the retry loop and exported so callers that need to
// participate in the same cancellation semantics can reuse it.
func Sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (p RetryPolicy) nextDelay(attempt int) time.Duration {
	// attempt starts at 1 for the first retry (after the first try).
	if attempt < 1 {
		return p.BaseDelay
	}
	d := p.BaseDelay << (attempt - 1)
	if p.MaxDelay > 0 && d > p.MaxDelay {
		d = p.MaxDelay
	}
	// Add +/-25% jitter to reduce thundering-herd when many callers
	// retry against the same recovering dependency.
	jitter := time.Duration(rand.Int64N(int64(d)/2+1)) - time.Duration(int64(d)/4)
	return d + jitter
}

// Retry invokes op up to policy.MaxAttempts times, backing off
// between attempts. It stops on the first nil return, on RetryIf
// returning false, or when ctx is done.
func Retry(ctx context.Context, policy RetryPolicy, op Operation) error {
	if policy.MaxAttempts <= 0 {
		policy.MaxAttempts = 1
	}
	retryIf := policy.RetryIf
	if retryIf == nil {
		retryIf = defaultRetryIf
	}
	var lastErr error
	for attempt := 1; attempt <= policy.MaxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			if lastErr != nil {
				return lastErr
			}
			return err
		}
		err := op(ctx)
		if err == nil {
			return nil
		}
		lastErr = err
		if attempt == policy.MaxAttempts || !retryIf(err) {
			return err
		}
		if sleepErr := Sleep(ctx, policy.nextDelay(attempt)); sleepErr != nil {
			return lastErr
		}
	}
	return lastErr
}

func defaultRetryIf(err error) bool {
	return !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded)
}

// WithTimeout wraps op with a per-attempt timeout. Useful when you
// want the retry loop to refresh the deadline each attempt rather
// than share a single budget across them.
func WithTimeout(per time.Duration, op Operation) Operation {
	return func(ctx context.Context) error {
		if per <= 0 {
			return op(ctx)
		}
		ctx, cancel := context.WithTimeout(ctx, per)
		defer cancel()
		return op(ctx)
	}
}

// BreakerState reports the current state of a CircuitBreaker.
type BreakerState int

const (
	StateClosed BreakerState = iota
	StateOpen
	StateHalfOpen
)

// CircuitBreaker is a minimal implementation with just enough
// behaviour for this project: close → open (after N consecutive
// failures) → half-open (after cooldown) → close (on a single
// success) or back to open (on any failure). Thread-safe.
type CircuitBreaker struct {
	name         string
	maxFailures  int
	cooldown     time.Duration
	mu           sync.Mutex
	state        BreakerState
	failures     int
	openedAt     time.Time
}

// NewCircuitBreaker constructs a breaker that opens after
// maxFailures consecutive errors and stays open for cooldown before
// it probes the dependency again. Panics on invalid arguments —
// callers should hard-code these at wiring time.
func NewCircuitBreaker(name string, maxFailures int, cooldown time.Duration) *CircuitBreaker {
	if maxFailures <= 0 {
		panic("maxFailures must be positive")
	}
	if cooldown <= 0 {
		panic("cooldown must be positive")
	}
	return &CircuitBreaker{name: name, maxFailures: maxFailures, cooldown: cooldown}
}

// Call runs op through the breaker. When the breaker is open it
// fails fast with ErrOpen; after cooldown a single probe call is
// allowed (half-open).
func (b *CircuitBreaker) Call(ctx context.Context, op Operation) error {
	if err := b.beforeCall(); err != nil {
		return err
	}
	err := op(ctx)
	b.afterCall(err)
	return err
}

// State is exported for metrics and diagnostics. Does not block.
func (b *CircuitBreaker) State() BreakerState {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.state
}

// ErrOpen is returned by Call when the breaker is open and not ready
// to probe.
var ErrOpen = errors.New("circuit breaker open")

func (b *CircuitBreaker) beforeCall() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.state == StateOpen {
		if time.Since(b.openedAt) < b.cooldown {
			return ErrOpen
		}
		// Move to half-open for a single probe. If that probe fails
		// afterCall will send us back to Open with a fresh timestamp.
		b.state = StateHalfOpen
	}
	return nil
}

func (b *CircuitBreaker) afterCall(err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err != nil {
		b.failures++
		if b.state == StateHalfOpen || b.failures >= b.maxFailures {
			b.state = StateOpen
			b.openedAt = time.Now()
		}
		return
	}
	b.failures = 0
	b.state = StateClosed
}

// Call is a convenience composition of timeout + retry + breaker in
// the canonical nesting order. Pass nil for any parameter to skip
// that layer.
func Call(
	ctx context.Context,
	breaker *CircuitBreaker,
	retry *RetryPolicy,
	perCallTimeout time.Duration,
	op Operation,
) error {
	inner := op
	if perCallTimeout > 0 {
		inner = WithTimeout(perCallTimeout, inner)
	}
	withRetry := inner
	if retry != nil {
		withRetry = func(ctx context.Context) error { return Retry(ctx, *retry, inner) }
	}
	if breaker == nil {
		return withRetry(ctx)
	}
	return breaker.Call(ctx, withRetry)
}
