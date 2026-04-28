package broker

import (
	"context"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/sirupsen/logrus"
)

// DedupeDecision reports the outcome of a ShouldProcess call so the
// caller can distinguish a first-delivery from a duplicate and ack
// accordingly without re-running side effects.
type DedupeDecision int

const (
	// DecisionProcess means the consumer should run its handler.
	DecisionProcess DedupeDecision = iota
	// DecisionSkip means the message is a duplicate; the consumer
	// should simply ack it and not re-run side effects.
	DecisionSkip
)

// ShouldProcess is the helper consumers use at the top of their
// handler. It enforces two properties:
//  1. messages without a MessageId go through (the broker didn't
//     promise us an id so we can't dedupe on one).
//  2. the idempotency Mark is best-effort — if the store fails,
//     we still run the handler: favouring at-least-once delivery over
//     complete correctness of the idempotency store when it's down.
//
// Retention is how long we remember the id for. It should be >> the
// broker's maximum redelivery window (including DLQ round-trips).
func ShouldProcess(ctx context.Context, store IdempotencyStore, msg amqp.Delivery, retention time.Duration) (DedupeDecision, error) {
	if store == nil || msg.MessageId == "" {
		return DecisionProcess, nil
	}
	seen, err := store.Seen(ctx, msg.MessageId)
	if err != nil {
		// Log but do not abort: a store outage must not stop consumption.
		logrus.WithError(err).WithField("message_id", msg.MessageId).
			Warn("idempotency store Seen failed; proceeding as first delivery")
		return DecisionProcess, nil
	}
	if seen {
		return DecisionSkip, nil
	}
	return DecisionProcess, nil
}

// MarkProcessed records a successful delivery. It is called after
// the handler returns without error so that failed handlers will be
// retried on redelivery (which is the whole point of Nack+requeue).
func MarkProcessed(ctx context.Context, store IdempotencyStore, msg amqp.Delivery, retention time.Duration) {
	if store == nil || msg.MessageId == "" {
		return
	}
	if err := store.Mark(ctx, msg.MessageId, retention); err != nil {
		logrus.WithError(err).WithField("message_id", msg.MessageId).
			Warn("idempotency store Mark failed; duplicates may run again on redelivery")
	}
}
