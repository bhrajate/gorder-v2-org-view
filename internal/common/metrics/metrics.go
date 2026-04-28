// Package metrics wires the Prometheus client for the gorder services.
//
// Design notes:
//   - A single package-level Registry is exposed so tests can register
//     ad-hoc collectors and each binary can decide whether to expose it
//     through its own HTTP mux or share common/server's.
//   - Command / query durations are bucketed for latency dashboards.
//   - The Client type is an adapter for the decorator.MetricsClient
//     interface, which expects a coarse Inc(key, v) API. We translate
//     its keys ("command.createorder.success") into labels so
//     Prometheus queries stay first-class.
package metrics

import (
	"net/http"
	"strings"
	"sync"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Registry is the default registry shared across packages in this binary.
// We do not use prometheus.DefaultRegisterer because it auto-registers
// process and go-runtime collectors that we prefer to opt into explicitly
// so tests can use a pristine registry.
var Registry = prometheus.NewRegistry()

var (
	commandDuration = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Namespace: "gorder",
			Name:      "command_duration_seconds",
			Help:      "Duration of application command handlers, in seconds.",
			Buckets:   prometheus.DefBuckets,
		},
		[]string{"service", "command", "status"},
	)
	queryDuration = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Namespace: "gorder",
			Name:      "query_duration_seconds",
			Help:      "Duration of application query handlers, in seconds.",
			Buckets:   prometheus.DefBuckets,
		},
		[]string{"service", "query", "status"},
	)
	decoratorEvents = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "gorder",
			Name:      "decorator_events_total",
			Help:      "Fallback counter fed by the legacy decorator.MetricsClient.Inc() calls.",
		},
		[]string{"service", "kind", "action", "outcome"},
	)
	eventsPublished = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "gorder",
			Name:      "events_published_total",
			Help:      "Domain events successfully published to the broker.",
		},
		[]string{"service", "event"},
	)
)

var setupOnce sync.Once

// Setup registers the standard metric collectors. It is safe to call
// multiple times (subsequent calls are no-ops). Call it exactly once per
// process, normally from main.
func Setup() {
	setupOnce.Do(func() {
		Registry.MustRegister(
			commandDuration,
			queryDuration,
			decoratorEvents,
			eventsPublished,
			collectors.NewGoCollector(),
			collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
		)
	})
}

// Handler returns an http.Handler serving the standard Prometheus text
// format. Mount it at "/metrics" — common/server does this automatically
// when the HTTP wrapper is used.
func Handler() http.Handler {
	return promhttp.HandlerFor(Registry, promhttp.HandlerOpts{Registry: Registry})
}

// Client is the adapter for the decorator.MetricsClient interface that
// keeps the legacy Inc(key, v) API functional while routing data through
// Prometheus. It labels by service so all four binaries can share the
// same registry in tests without metric collisions.
type Client struct {
	service string
}

// NewClient builds a Client bound to the given service name. The zero
// value is not usable — always go through NewClient.
func NewClient(service string) Client {
	if service == "" {
		service = "unknown"
	}
	return Client{service: service}
}

// Inc satisfies decorator.MetricsClient. The decorator passes keys in
// the form "command.<name>.duration" / "command.<name>.success" /
// "command.<name>.failure" (and the same for "querys."); we split once
// to produce tidy labels.
func (c Client) Inc(key string, value int) {
	parts := strings.Split(key, ".")
	if len(parts) != 3 {
		decoratorEvents.WithLabelValues(c.service, "unknown", key, "unknown").Add(float64(value))
		return
	}
	kind, action, outcome := parts[0], parts[1], parts[2]
	decoratorEvents.WithLabelValues(c.service, kind, action, outcome).Add(float64(value))
}

// ObserveCommand records a command handler duration. Called from
// application wiring when the new histogram API is preferred over Inc.
func (c Client) ObserveCommand(command, status string, seconds float64) {
	commandDuration.WithLabelValues(c.service, command, status).Observe(seconds)
}

// ObserveQuery records a query handler duration.
func (c Client) ObserveQuery(query, status string, seconds float64) {
	queryDuration.WithLabelValues(c.service, query, status).Observe(seconds)
}

// IncEvent increments the events_published_total counter.
func (c Client) IncEvent(event string) {
	eventsPublished.WithLabelValues(c.service, event).Inc()
}
