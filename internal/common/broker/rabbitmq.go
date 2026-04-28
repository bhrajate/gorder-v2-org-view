package broker

import (
	"context"
	"fmt"
	"time"

	_ "github.com/Nicknamezz00/gorder-v2/common/config"
	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/sirupsen/logrus"
	"github.com/spf13/viper"
	"go.opentelemetry.io/otel"
)

const (
	DLX                = "dlx"
	DLQ                = "dlq"
	amqpRetryHeaderKey = "x-retry-count"
)

// maxRetryCount is looked up lazily from viper on first call to HandleRetry
// to avoid reading config at package init time.
func getMaxRetryCount() int64 {
	return viper.GetInt64("rabbitmq.max-retry")
}

// Connect dials RabbitMQ and declares the exchanges / dead-letter infrastructure
// used by the project. It returns the open channel, a closer that shuts down
// the underlying connection, and an error if any step fails.
//
// Callers MUST check the returned error and decide how to react (retry, exit,
// etc.). Previous versions of this helper called logrus.Fatal internally, which
// made it impossible to run cleanup code or coordinate graceful shutdown.
func Connect(user, password, host, port string) (*amqp.Channel, func() error, error) {
	address := fmt.Sprintf("amqp://%s:%s@%s:%s", user, password, host, port)
	conn, err := amqp.Dial(address)
	if err != nil {
		return nil, nil, fmt.Errorf("rabbitmq dial %s: %w", host, err)
	}
	ch, err := conn.Channel()
	if err != nil {
		_ = conn.Close()
		return nil, nil, fmt.Errorf("rabbitmq open channel: %w", err)
	}
	if err := ch.ExchangeDeclare(EventOrderCreated, "direct", true, false, false, false, nil); err != nil {
		_ = ch.Close()
		_ = conn.Close()
		return nil, nil, fmt.Errorf("declare exchange %s: %w", EventOrderCreated, err)
	}
	if err := ch.ExchangeDeclare(EventOrderPaid, "fanout", true, false, false, false, nil); err != nil {
		_ = ch.Close()
		_ = conn.Close()
		return nil, nil, fmt.Errorf("declare exchange %s: %w", EventOrderPaid, err)
	}
	if err := createDLX(ch); err != nil {
		_ = ch.Close()
		_ = conn.Close()
		return nil, nil, fmt.Errorf("declare dlx: %w", err)
	}
	return ch, conn.Close, nil
}

func createDLX(ch *amqp.Channel) error {
	q, err := ch.QueueDeclare("share_queue", true, false, false, false, nil)
	if err != nil {
		return err
	}
	if err := ch.ExchangeDeclare(DLX, "fanout", true, false, false, false, nil); err != nil {
		return err
	}
	if err := ch.QueueBind(q.Name, "", DLX, false, nil); err != nil {
		return err
	}
	_, err = ch.QueueDeclare(DLQ, true, false, false, false, nil)
	return err
}

// HandleRetry publishes d either back onto its originating exchange
// (for a retry with exponential-ish backoff) or to the DLQ if:
//   - the caller flagged the error as Fatal (business-level: retrying
//     would never succeed), or
//   - the per-message retry budget has been exhausted.
//
// handleErr may be nil for legacy callers; the behaviour then matches
// the pre-Phase-4 code (always retry until budget exhausted).
func HandleRetry(ctx context.Context, ch *amqp.Channel, d *amqp.Delivery, handleErr error) error {
	maxRetryCount := getMaxRetryCount()
	if d.Headers == nil {
		d.Headers = amqp.Table{}
	}
	retryCount, ok := d.Headers[amqpRetryHeaderKey].(int64)
	if !ok {
		retryCount = 0
	}

	// Fatal errors short-circuit to DLQ on the first occurrence so we
	// don't waste the retry budget on something that cannot possibly
	// succeed (e.g. malformed JSON, schema-incompatible event).
	if IsFatal(handleErr) {
		logrus.WithFields(logrus.Fields{
			"message_id": d.MessageId,
			"reason":     "fatal",
			"error":      handleErr.Error(),
		}).Warn("routing message to dlq")
		return publishToDLQ(ctx, ch, d)
	}

	retryCount++
	d.Headers[amqpRetryHeaderKey] = retryCount

	if retryCount >= maxRetryCount {
		logrus.WithFields(logrus.Fields{
			"message_id":  d.MessageId,
			"retry_count": retryCount,
			"reason":      "budget_exhausted",
		}).Warn("routing message to dlq")
		return publishToDLQ(ctx, ch, d)
	}
	logrus.WithFields(logrus.Fields{
		"message_id":  d.MessageId,
		"retry_count": retryCount,
	}).Info("retrying message")
	// Backoff caps at 30s so a long-tail of transient failures doesn't
	// stall the queue for minutes on end.
	backoff := time.Second * time.Duration(retryCount)
	if backoff > 30*time.Second {
		backoff = 30 * time.Second
	}
	time.Sleep(backoff)
	return ch.PublishWithContext(ctx, d.Exchange, d.RoutingKey, false, false, amqp.Publishing{
		Headers:      d.Headers,
		ContentType:  "application/json",
		Body:         d.Body,
		DeliveryMode: amqp.Persistent,
		MessageId:    d.MessageId,
	})
}

func publishToDLQ(ctx context.Context, ch *amqp.Channel, d *amqp.Delivery) error {
	return ch.PublishWithContext(ctx, "", DLQ, false, false, amqp.Publishing{
		Headers:      d.Headers,
		ContentType:  "application/json",
		Body:         d.Body,
		DeliveryMode: amqp.Persistent,
		MessageId:    d.MessageId,
	})
}

type RabbitMQHeaderCarrier map[string]interface{}

func (r RabbitMQHeaderCarrier) Get(key string) string {
	value, ok := r[key]
	if !ok {
		return ""
	}
	s, _ := value.(string)
	return s
}

func (r RabbitMQHeaderCarrier) Set(key string, value string) {
	r[key] = value
}

func (r RabbitMQHeaderCarrier) Keys() []string {
	keys := make([]string, 0, len(r))
	for key := range r {
		keys = append(keys, key)
	}
	return keys
}

func InjectRabbitMQHeaders(ctx context.Context) map[string]interface{} {
	carrier := make(RabbitMQHeaderCarrier)
	otel.GetTextMapPropagator().Inject(ctx, carrier)
	return carrier
}

func ExtractRabbitMQHeaders(ctx context.Context, headers map[string]interface{}) context.Context {
	return otel.GetTextMapPropagator().Extract(ctx, RabbitMQHeaderCarrier(headers))
}
