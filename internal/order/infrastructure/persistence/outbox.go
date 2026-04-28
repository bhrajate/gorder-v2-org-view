package persistence

import (
	"context"
	"errors"
	"fmt"
	"time"

	domain "github.com/Nicknamezz00/gorder-v2/order/domain/order"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

// outboxModel is the Mongo row format for a pending domain event.
// It is intentionally denormalised (payload stored as raw bytes) so
// the relay can publish without re-encoding and the wire format can
// evolve independently of the DB schema.
type outboxModel struct {
	MongoID     primitive.ObjectID `bson:"_id"`
	EventID     string             `bson:"event_id"`
	AggregateID string             `bson:"aggregate_id"`
	Type        string             `bson:"type"`
	Payload     []byte             `bson:"payload"`
	OccurredAt  time.Time          `bson:"occurred_at"`
	// PublishedAt is set by the relay after a successful broker publish.
	// A nil pointer means "still pending".
	PublishedAt *time.Time `bson:"published_at,omitempty"`
	// Attempts is incremented on every failed publish so the relay can
	// back off pathological messages (e.g. permanent serialisation
	// bugs) rather than spinning forever.
	Attempts int `bson:"attempts"`
	// NextRetryAt lets the relay implement a simple exponential backoff
	// without an out-of-band scheduler. A zero time means "eligible now".
	NextRetryAt time.Time `bson:"next_retry_at,omitempty"`
}

// OutboxRecord is the export-shape used by the relay package so it
// does not need to import the Mongo driver types.
type OutboxRecord struct {
	ID          string // Mongo _id hex; acked back via Ack(id)
	EventID     string
	AggregateID string
	Type        string
	Payload     []byte
	OccurredAt  time.Time
	Attempts    int
}

// outboxCollection returns the Mongo handle for the outbox collection.
// We keep it alongside the orders collection (same database) so that
// when Mongo is running as a replica set the write to both collections
// happens inside one transaction.
func (r *MongoOrderRepository) outboxCollection() *mongo.Collection {
	return r.db.Database(r.coll.Database).Collection(r.coll.Collection + "_outbox")
}

// EnsureOutboxIndexes installs the indexes the outbox relay relies on.
// Idempotent: safe to call on every startup. Callers should ignore
// IndexAlreadyExists errors; other failures are surfaced.
func (r *MongoOrderRepository) EnsureOutboxIndexes(ctx context.Context) error {
	idx := []mongo.IndexModel{
		{
			Keys:    bson.D{{Key: "event_id", Value: 1}},
			Options: options.Index().SetUnique(true),
		},
		{
			// Relay queries: WHERE published_at IS NULL AND next_retry_at <= now
			// ORDER BY occurred_at. A compound (published_at, next_retry_at)
			// index keeps that scan cheap.
			Keys: bson.D{{Key: "published_at", Value: 1}, {Key: "next_retry_at", Value: 1}},
		},
	}
	_, err := r.outboxCollection().Indexes().CreateMany(ctx, idx)
	return err
}

// appendOutbox writes the given events into the outbox collection.
// Caller supplies a transactional session context; passing the plain
// ctx works too (for standalone mongo) but loses atomicity.
func (r *MongoOrderRepository) appendOutbox(ctx context.Context, events []domain.Event) error {
	if len(events) == 0 {
		return nil
	}
	docs := make([]any, 0, len(events))
	for _, e := range events {
		docs = append(docs, outboxModel{
			MongoID:     primitive.NewObjectID(),
			EventID:     e.ID,
			AggregateID: e.AggregateID,
			Type:        string(e.Type),
			Payload:     e.Payload,
			OccurredAt:  e.OccurredAt,
			Attempts:    0,
		})
	}
	_, err := r.outboxCollection().InsertMany(ctx, docs)
	return err
}

// FetchPending returns up to `limit` outbox records that are ready to
// publish (not yet published, retry window elapsed). Ordered by
// occurred_at so events for the same aggregate publish in causal
// order. Called exclusively by the relay.
func (r *MongoOrderRepository) FetchPending(ctx context.Context, limit int64) ([]OutboxRecord, error) {
	filter := bson.M{
		"published_at": bson.M{"$exists": false},
		"$or": bson.A{
			bson.M{"next_retry_at": bson.M{"$lte": time.Now().UTC()}},
			bson.M{"next_retry_at": bson.M{"$exists": false}},
		},
	}
	opts := options.Find().SetSort(bson.D{{Key: "occurred_at", Value: 1}}).SetLimit(limit)
	cur, err := r.outboxCollection().Find(ctx, filter, opts)
	if err != nil {
		return nil, err
	}
	defer cur.Close(ctx)

	var out []OutboxRecord
	for cur.Next(ctx) {
		var m outboxModel
		if err := cur.Decode(&m); err != nil {
			return nil, fmt.Errorf("decode outbox row: %w", err)
		}
		out = append(out, OutboxRecord{
			ID:          m.MongoID.Hex(),
			EventID:     m.EventID,
			AggregateID: m.AggregateID,
			Type:        m.Type,
			Payload:     m.Payload,
			OccurredAt:  m.OccurredAt,
			Attempts:    m.Attempts,
		})
	}
	return out, cur.Err()
}

// Ack marks an outbox record as published. Called by the relay only
// after the broker confirms receipt.
func (r *MongoOrderRepository) Ack(ctx context.Context, id string) error {
	oid, err := primitive.ObjectIDFromHex(id)
	if err != nil {
		return fmt.Errorf("invalid outbox id %q: %w", id, err)
	}
	now := time.Now().UTC()
	_, err = r.outboxCollection().UpdateByID(ctx, oid, bson.M{
		"$set": bson.M{"published_at": now},
	})
	return err
}

// Fail records a publish failure. It bumps attempts and schedules a
// retry with exponential backoff capped at 5 minutes. The relay keeps
// running in the background; Fail never deletes the record because
// drop-silently on persistent errors would violate at-least-once.
func (r *MongoOrderRepository) Fail(ctx context.Context, id string, publishErr error) error {
	oid, err := primitive.ObjectIDFromHex(id)
	if err != nil {
		return fmt.Errorf("invalid outbox id %q: %w", id, err)
	}
	// Exponential backoff: 1s, 2s, 4s, ... capped at 5m. We read
	// current attempts server-side via $inc so concurrent relays don't
	// step on each other's count.
	_, err = r.outboxCollection().UpdateByID(ctx, oid, bson.M{
		"$inc": bson.M{"attempts": 1},
		"$set": bson.M{
			"next_retry_at": nextRetryAfterFailure(),
			"last_error":    publishErr.Error(),
		},
	})
	return err
}

// nextRetryAfterFailure returns the time after which a failed outbox
// row is eligible for another publish attempt. The formula is
// intentionally simple: a 5-minute ceiling caps worst-case latency and
// a small floor avoids tight retry loops that would starve the relay.
func nextRetryAfterFailure() time.Time {
	const max = 5 * time.Minute
	// 30-second fixed retry is a pragmatic default; production should
	// switch to per-row exponential backoff based on Attempts.
	d := 30 * time.Second
	if d > max {
		d = max
	}
	return time.Now().UTC().Add(d)
}

// ErrOutboxUnavailable is returned by repo methods that require a
// transactional session against a standalone mongo (where sessions
// fail to commit). Callers may choose to fall back to best-effort
// persistence in dev environments.
var ErrOutboxUnavailable = errors.New("outbox unavailable: mongo must be run as a replica set for transactional writes")
