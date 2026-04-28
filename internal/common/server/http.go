package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/Nicknamezz00/gorder-v2/common/metrics"
	"github.com/Nicknamezz00/gorder-v2/common/middleware"
	"github.com/gin-gonic/gin"
	"github.com/sirupsen/logrus"
	"github.com/spf13/viper"
	"go.opentelemetry.io/contrib/instrumentation/github.com/gin-gonic/gin/otelgin"
)

// HTTPOptions tunes the ergonomics of RunHTTPServerWithContext without
// bloating the call site. Zero-valued fields fall back to sensible
// defaults so callers only specify what they care about.
type HTTPOptions struct {
	// ShutdownTimeout bounds how long Shutdown waits for in-flight
	// requests before returning. Should be < k8s terminationGracePeriodSeconds.
	ShutdownTimeout time.Duration
	// Probes, if non-nil, installs /healthz and /readyz routes.
	Probes *ProbeSet
	// EnableMetrics mounts the /metrics Prometheus endpoint.
	EnableMetrics bool
}

// RunHTTPServer is the legacy entry point kept for backwards compatibility
// with services that have not yet migrated to graceful-shutdown aware mains.
// New code should use RunHTTPServerWithContext.
func RunHTTPServer(serviceName string, wrapper func(router *gin.Engine)) {
	addr := viper.Sub(serviceName).GetString("http-addr")
	if addr == "" {
		panic("empty http address")
	}
	RunHTTPServerOnAddr(addr, wrapper)
}

func RunHTTPServerOnAddr(addr string, wrapper func(router *gin.Engine)) {
	apiRouter := gin.New()
	setMiddlewares(apiRouter)
	wrapper(apiRouter)
	apiRouter.Group("/api")
	if err := apiRouter.Run(addr); err != nil {
		panic(err)
	}
}

// RunHTTPServerWithContext starts an HTTP server that shuts down cleanly
// when ctx is cancelled. Returns nil on a clean stop.
//
// The shutdownTimeout is a legacy positional arg kept for existing
// callers; new code should use RunHTTPServerWithOptions.
func RunHTTPServerWithContext(
	ctx context.Context,
	serviceName string,
	shutdownTimeout time.Duration,
	wrapper func(router *gin.Engine),
) error {
	return RunHTTPServerWithOptions(ctx, serviceName, HTTPOptions{
		ShutdownTimeout: shutdownTimeout,
	}, wrapper)
}

// RunHTTPServerWithOptions is the preferred entry point for new services.
// It installs healthz/readyz/metrics based on opts, then delegates to the
// caller-supplied wrapper to register domain routes.
func RunHTTPServerWithOptions(
	ctx context.Context,
	serviceName string,
	opts HTTPOptions,
	wrapper func(router *gin.Engine),
) error {
	addr := viper.Sub(serviceName).GetString("http-addr")
	if addr == "" {
		return fmt.Errorf("http-addr not configured for service %q", serviceName)
	}
	return runHTTPServerOnAddr(ctx, addr, opts, wrapper)
}

func runHTTPServerOnAddr(
	ctx context.Context,
	addr string,
	opts HTTPOptions,
	wrapper func(router *gin.Engine),
) error {
	router := gin.New()
	setMiddlewares(router)

	// Health and metrics routes are intentionally registered BEFORE the
	// domain wrapper: that way a slow/crash-looping app router cannot
	// break probes or scraping (and k8s can rescue us via liveness).
	if opts.Probes != nil {
		opts.Probes.Install(router)
	}
	if opts.EnableMetrics {
		router.GET("/metrics", gin.WrapH(metrics.Handler()))
	}
	wrapper(router)

	srv := &http.Server{
		Addr:              addr,
		Handler:           router,
		ReadHeaderTimeout: 5 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logrus.WithField("addr", addr).Info("http server listening")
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
		logrus.WithField("addr", addr).Info("http server stopping")
		shutdownTimeout := opts.ShutdownTimeout
		if shutdownTimeout <= 0 {
			shutdownTimeout = 20 * time.Second
		}
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("http shutdown: %w", err)
		}
		return <-errCh
	}
}

// RunHTTPServerOnAddrWithContext is preserved for any external caller
// that was already using the explicit-addr variant.
func RunHTTPServerOnAddrWithContext(
	ctx context.Context,
	addr string,
	shutdownTimeout time.Duration,
	wrapper func(router *gin.Engine),
) error {
	return runHTTPServerOnAddr(ctx, addr, HTTPOptions{ShutdownTimeout: shutdownTimeout}, wrapper)
}

func setMiddlewares(r *gin.Engine) {
	r.Use(middleware.StructuredLog(logrus.NewEntry(logrus.StandardLogger())))
	r.Use(gin.Recovery())
	r.Use(middleware.RequestLog(logrus.NewEntry(logrus.StandardLogger())))
	r.Use(otelgin.Middleware("default_server"))
}
