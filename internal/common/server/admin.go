package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/Nicknamezz00/gorder-v2/common/metrics"
	"github.com/gin-gonic/gin"
	"github.com/sirupsen/logrus"
)

// AdminOptions describes the admin HTTP server that runs alongside
// non-HTTP services (like stock's gRPC server). It hosts probes and
// /metrics on a separate port so operational concerns never compete
// with business traffic for sockets.
type AdminOptions struct {
	Addr            string
	ShutdownTimeout time.Duration
	Probes          *ProbeSet
	EnableMetrics   bool
}

// RunAdminServer starts a minimal HTTP server that serves /healthz,
// /readyz and /metrics. Intended for services whose primary interface
// is gRPC. Returns nil on a graceful stop.
func RunAdminServer(ctx context.Context, opts AdminOptions) error {
	if opts.Addr == "" {
		return fmt.Errorf("admin addr is required")
	}
	gin.SetMode(gin.ReleaseMode) // keep admin logs quiet

	r := gin.New()
	r.Use(gin.Recovery())
	if opts.Probes != nil {
		opts.Probes.Install(r)
	}
	if opts.EnableMetrics {
		r.GET("/metrics", gin.WrapH(metrics.Handler()))
	}

	srv := &http.Server{
		Addr:              opts.Addr,
		Handler:           r,
		ReadHeaderTimeout: 5 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logrus.WithField("addr", opts.Addr).Info("admin server listening")
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}
		errCh <- nil
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		shutdownTimeout := opts.ShutdownTimeout
		if shutdownTimeout <= 0 {
			shutdownTimeout = 10 * time.Second
		}
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("admin shutdown: %w", err)
		}
		return <-errCh
	}
}
