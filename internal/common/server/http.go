package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/Nicknamezz00/gorder-v2/common/middleware"
	"github.com/gin-gonic/gin"
	"github.com/sirupsen/logrus"
	"github.com/spf13/viper"
	"go.opentelemetry.io/contrib/instrumentation/github.com/gin-gonic/gin/otelgin"
)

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
// when ctx is cancelled. It blocks until either the server returns from
// ListenAndServe or the caller triggers shutdown via ctx, then returns the
// appropriate error (nil for a graceful stop).
//
// The shutdownTimeout caps how long the server waits for in-flight requests
// to complete after ctx is cancelled. It should be less than the container
// orchestrator's terminationGracePeriodSeconds so k8s has time to forward
// the stop signal.
func RunHTTPServerWithContext(
	ctx context.Context,
	serviceName string,
	shutdownTimeout time.Duration,
	wrapper func(router *gin.Engine),
) error {
	addr := viper.Sub(serviceName).GetString("http-addr")
	if addr == "" {
		return fmt.Errorf("http-addr not configured for service %q", serviceName)
	}
	return RunHTTPServerOnAddrWithContext(ctx, addr, shutdownTimeout, wrapper)
}

func RunHTTPServerOnAddrWithContext(
	ctx context.Context,
	addr string,
	shutdownTimeout time.Duration,
	wrapper func(router *gin.Engine),
) error {
	router := gin.New()
	setMiddlewares(router)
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

func setMiddlewares(r *gin.Engine) {
	r.Use(middleware.StructuredLog(logrus.NewEntry(logrus.StandardLogger())))
	r.Use(gin.Recovery())
	r.Use(middleware.RequestLog(logrus.NewEntry(logrus.StandardLogger())))
	r.Use(otelgin.Middleware("default_server"))
}
