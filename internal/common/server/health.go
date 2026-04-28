package server

import (
	"context"
	"net/http"
	"sync"

	"github.com/gin-gonic/gin"
)

// ReadinessCheck is a named probe. The function returns nil when the
// dependency is ready to serve traffic, or a non-nil error otherwise.
// Checks should be fast (under 100ms typically) — if a probe needs to
// do real I/O, use context.WithTimeout internally.
type ReadinessCheck func(ctx context.Context) error

// ProbeSet registers liveness-independent readiness checks. /healthz is
// always 200 while the process runs (it only signals "don't restart me"
// to k8s); /readyz goes 503 as soon as any check fails (it signals
// "don't send me traffic").
type ProbeSet struct {
	mu     sync.RWMutex
	checks map[string]ReadinessCheck
}

func NewProbeSet() *ProbeSet {
	return &ProbeSet{checks: make(map[string]ReadinessCheck)}
}

// Register adds a readiness probe. Duplicates overwrite — useful during
// wire-up where you might replace a stub check with a real one.
func (p *ProbeSet) Register(name string, check ReadinessCheck) {
	if name == "" || check == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.checks[name] = check
}

// Install mounts /healthz and /readyz on the given gin router.
func (p *ProbeSet) Install(r *gin.Engine) {
	r.GET("/healthz", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"status": "ok"}) })
	r.GET("/readyz", p.readyHandler)
}

func (p *ProbeSet) readyHandler(c *gin.Context) {
	p.mu.RLock()
	checks := make(map[string]ReadinessCheck, len(p.checks))
	for k, v := range p.checks {
		checks[k] = v
	}
	p.mu.RUnlock()

	results := make(map[string]string, len(checks))
	healthy := true
	for name, check := range checks {
		if err := check(c.Request.Context()); err != nil {
			results[name] = err.Error()
			healthy = false
		} else {
			results[name] = "ok"
		}
	}
	status := http.StatusOK
	if !healthy {
		status = http.StatusServiceUnavailable
	}
	c.JSON(status, gin.H{"status": statusWord(healthy), "checks": results})
}

func statusWord(ok bool) string {
	if ok {
		return "ready"
	}
	return "unready"
}
