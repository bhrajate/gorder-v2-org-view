// Package redislock implements the Locker port backed by Redis SET NX.
//
// Having a dedicated adapter (instead of calling redis.SetNX directly
// from application code) means the application package has no hard
// dependency on go-redis; tests can substitute a nil-op implementation.
package redislock

import (
	"context"
	"time"

	"github.com/Nicknamezz00/gorder-v2/common/handler/redis"
	appports "github.com/Nicknamezz00/gorder-v2/stock/app/ports"
)

// Locker acquires a Redis-backed advisory lock with a TTL. The TTL
// protects against holders that crash without releasing; it is not a
// strict fairness guarantee.
type Locker struct {
	ttl time.Duration
}

func NewLocker(ttl time.Duration) *Locker {
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	return &Locker{ttl: ttl}
}

var _ appports.Locker = (*Locker)(nil)

func (l *Locker) Lock(ctx context.Context, key string) error {
	return redis.SetNX(ctx, redis.LocalClient(), key, "1", l.ttl)
}

func (l *Locker) Unlock(ctx context.Context, key string) error {
	return redis.Del(ctx, redis.LocalClient(), key)
}
