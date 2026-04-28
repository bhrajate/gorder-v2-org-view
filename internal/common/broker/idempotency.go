package broker

import (
	"context"
	"sync"
	"time"
)

// IdempotencyStore keeps track of message ids we have already
// processed so that a redelivery (from the broker retrying, or from
// our outbox relay producing a duplicate) does not re-run the side
// effects. See also: PR-1 outbox relay which deliberately emits on
// message.Id so consumers can key on it.
//
// Seen returns (true, nil) if the message has already been processed.
// Mark records a new processed id with an optional TTL; implementations
// are free to use the TTL for eviction (in-memory does; a Redis-backed
// one would forward it as EXPIRE; a SQL one would run a scheduled
// DELETE WHERE processed_at < now - retention).
type IdempotencyStore interface {
	Seen(ctx context.Context, id string) (bool, error)
	Mark(ctx context.Context, id string, ttl time.Duration) error
}

// InMemoryIdempotencyStore is adequate for single-replica deployments
// and tests. It is NOT safe to use across multiple replicas because
// each would have its own set — redeliveries to a different replica
// would still re-run side effects. Switch to a shared store (Redis,
// Mongo with TTL index, Postgres) before scaling horizontally.
type InMemoryIdempotencyStore struct {
	mu   sync.Mutex
	seen map[string]time.Time
	// sweepEvery controls how often we purge expired entries so the
	// map does not grow unboundedly. Zero disables sweeping — use a
	// negative value like time.Hour only in tests.
	sweepEvery time.Duration
	lastSweep  time.Time
}

// NewInMemoryIdempotencyStore builds a store that sweeps expired
// entries lazily (on each Mark call, at most once per hour) so the
// memory cost stays proportional to live TTLs rather than all-time
// traffic.
func NewInMemoryIdempotencyStore() *InMemoryIdempotencyStore {
	return &InMemoryIdempotencyStore{
		seen:       make(map[string]time.Time),
		sweepEvery: time.Hour,
	}
}

func (s *InMemoryIdempotencyStore) Seen(_ context.Context, id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	expire, ok := s.seen[id]
	if !ok {
		return false, nil
	}
	if !expire.IsZero() && time.Now().After(expire) {
		delete(s.seen, id)
		return false, nil
	}
	return true, nil
}

func (s *InMemoryIdempotencyStore) Mark(_ context.Context, id string, ttl time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var expire time.Time
	if ttl > 0 {
		expire = time.Now().Add(ttl)
	}
	s.seen[id] = expire
	s.maybeSweep()
	return nil
}

// maybeSweep walks the map and drops expired entries. Held under the
// existing mu so we can reuse the caller's critical section — cheaper
// than taking the lock twice.
func (s *InMemoryIdempotencyStore) maybeSweep() {
	if s.sweepEvery <= 0 {
		return
	}
	now := time.Now()
	if now.Sub(s.lastSweep) < s.sweepEvery {
		return
	}
	s.lastSweep = now
	for k, exp := range s.seen {
		if !exp.IsZero() && now.After(exp) {
			delete(s.seen, k)
		}
	}
}
