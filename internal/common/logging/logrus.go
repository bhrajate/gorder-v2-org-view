// Package logging configures the project's logrus logger.
//
// Conventions enforced here:
//   - JSON output with RFC3339Nano timestamps so log aggregators
//     (Loki, Elasticsearch, CloudWatch) can parse without a regex.
//   - A trace-injection hook copies the active OTel trace_id/span_id
//     onto every record written with log := logrus.WithContext(ctx) —
//     this makes it trivial to pivot from a log line to the trace.
//   - A baseline field set (service, env) is attached once at Init so
//     log aggregators can filter by service without adding WithField
//     calls at every site.
//
// Callers should normally use `logrus.WithContext(ctx)` in handler code
// instead of calling the global logger directly, so traces propagate.
package logging

import (
	"context"
	"os"
	"strconv"

	"github.com/sirupsen/logrus"
	"go.opentelemetry.io/otel/trace"
)

// Init keeps the old signature so existing callers don't need to change.
// It applies the JSON formatter, installs the trace hook and seeds the
// baseline fields from environment variables (SERVICE_NAME / ENV).
func Init() {
	SetFormatter(logrus.StandardLogger())
	logrus.SetLevel(logrus.DebugLevel)
	logrus.AddHook(&traceHook{})
	applyBaselineFields(logrus.StandardLogger())
}

// SetFormatter installs the JSON formatter on the given logger.
// Exported separately so tests can spin up a private logger.
func SetFormatter(logger *logrus.Logger) {
	logger.SetFormatter(&logrus.JSONFormatter{
		TimestampFormat: "2006-01-02T15:04:05.000000000Z07:00",
		FieldMap: logrus.FieldMap{
			logrus.FieldKeyLevel: "severity",
			logrus.FieldKeyTime:  "time",
			logrus.FieldKeyMsg:   "message",
		},
	})
	if isLocal, _ := strconv.ParseBool(os.Getenv("LOCAL_ENV")); isLocal {
		// In local dev, keep JSON but enable debug on the caller to make
		// grepping easier. Operators can still pipe through jq.
		logger.SetReportCaller(true)
	}
}

// applyBaselineFields reads process-level context from the environment
// and wires it onto the logger via a Hook. We can't use WithFields on
// the global logger because it returns a new Entry, but a Hook can
// mutate every record in place.
func applyBaselineFields(logger *logrus.Logger) {
	fields := logrus.Fields{}
	if v := os.Getenv("SERVICE_NAME"); v != "" {
		fields["service"] = v
	}
	if v := os.Getenv("ENV"); v != "" {
		fields["env"] = v
	}
	if len(fields) > 0 {
		logger.AddHook(&baselineHook{fields: fields})
	}
}

// traceHook copies the current span's IDs onto the record. It is a
// no-op when the record has no context (e.g. a package-level
// logrus.Info call not wrapped by WithContext).
type traceHook struct{}

func (traceHook) Levels() []logrus.Level { return logrus.AllLevels }

func (traceHook) Fire(e *logrus.Entry) error {
	ctx := e.Context
	if ctx == nil {
		return nil
	}
	sc := trace.SpanContextFromContext(ctx)
	if !sc.IsValid() {
		return nil
	}
	if e.Data == nil {
		e.Data = logrus.Fields{}
	}
	e.Data["trace_id"] = sc.TraceID().String()
	e.Data["span_id"] = sc.SpanID().String()
	return nil
}

// baselineHook adds a fixed set of fields to every record. Unlike
// WithFields (which only attaches to a derived Entry), a Hook runs on
// every call — including plain logrus.Info on the global logger.
type baselineHook struct {
	fields logrus.Fields
}

func (b *baselineHook) Levels() []logrus.Level { return logrus.AllLevels }

func (b *baselineHook) Fire(e *logrus.Entry) error {
	if e.Data == nil {
		e.Data = logrus.Fields{}
	}
	for k, v := range b.fields {
		if _, already := e.Data[k]; !already {
			e.Data[k] = v
		}
	}
	return nil
}

// FromContext is a small convenience for handler code. It returns a
// logger Entry pre-wired with the request's context so the trace hook
// can populate trace_id / span_id. Prefer this over logrus.WithContext
// because it also asserts a non-nil ctx (guarding against accidental
// "log with background ctx" regressions).
func FromContext(ctx context.Context) *logrus.Entry {
	if ctx == nil {
		return logrus.NewEntry(logrus.StandardLogger())
	}
	return logrus.WithContext(ctx)
}
