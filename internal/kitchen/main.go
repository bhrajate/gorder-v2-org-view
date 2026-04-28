package main

import (
	"context"
	"errors"
	"fmt"
	"os/signal"
	"syscall"
	"time"

	"github.com/Nicknamezz00/gorder-v2/common/broker"
	grpcClient "github.com/Nicknamezz00/gorder-v2/common/client"
	"github.com/Nicknamezz00/gorder-v2/common/config"
	"github.com/Nicknamezz00/gorder-v2/common/logging"
	"github.com/Nicknamezz00/gorder-v2/common/metrics"
	"github.com/Nicknamezz00/gorder-v2/common/server"
	"github.com/Nicknamezz00/gorder-v2/common/tracing"
	"github.com/Nicknamezz00/gorder-v2/kitchen/app"
	"github.com/Nicknamezz00/gorder-v2/kitchen/app/command"
	"github.com/Nicknamezz00/gorder-v2/kitchen/infrastructure/grpcclient"
	"github.com/Nicknamezz00/gorder-v2/kitchen/infrastructure/messaging"
	"github.com/sirupsen/logrus"
	"github.com/spf13/viper"
	"golang.org/x/sync/errgroup"
)

func init() {
	logging.Init()
}

func main() {
	if err := run(); err != nil {
		logrus.WithError(err).Fatal("kitchen service exited with error")
	}
}

func run() error {
	required := append(config.CommonRequirements(),
		config.Requirement{Key: "kitchen.service-name"},
		config.Requirement{Key: "kitchen.admin-addr"},
		// Order service discovery — kitchen calls order gRPC directly.
		config.Requirement{Key: "order.service-name"},
	)
	if err := config.Validate(required); err != nil {
		return err
	}
	serviceName := viper.GetString("kitchen.service-name")

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	shutdownTracing, err := tracing.InitJaegerProvider(viper.GetString("jaeger.url"), serviceName)
	if err != nil {
		return fmt.Errorf("init tracing: %w", err)
	}
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := shutdownTracing(shutdownCtx); err != nil {
			logrus.WithError(err).Warn("tracing shutdown failed")
		}
	}()

	metrics.Setup()

	deps, err := buildDependencies(ctx)
	if err != nil {
		return fmt.Errorf("build dependencies: %w", err)
	}
	defer deps.Close()

	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		return deps.Consumer.Run(gctx)
	})
	g.Go(func() error {
		return server.RunAdminServer(gctx, server.AdminOptions{
			Addr:          viper.GetString("kitchen.admin-addr"),
			Probes:        deps.Probes,
			EnableMetrics: true,
		})
	})

	logrus.WithField("service", serviceName).Info("kitchen service started")

	if err := g.Wait(); err != nil && !errors.Is(err, context.Canceled) {
		return err
	}
	logrus.Info("kitchen service stopped gracefully")
	return nil
}

type dependencies struct {
	App        app.Application
	Consumer   *messaging.OrderPaidConsumer
	Probes     *server.ProbeSet
	cleanupFns []func()
}

func (d *dependencies) Close() {
	for i := len(d.cleanupFns) - 1; i >= 0; i-- {
		d.cleanupFns[i]()
	}
}

func buildDependencies(ctx context.Context) (*dependencies, error) {
	deps := &dependencies{Probes: server.NewProbeSet()}

	// --- Order gRPC client ---------------------------------------------------
	orderRPC, closeOrder, err := grpcClient.NewOrderGRPCClient(ctx)
	if err != nil {
		return nil, fmt.Errorf("order grpc client: %w", err)
	}
	deps.cleanupFns = append(deps.cleanupFns, func() {
		if err := closeOrder(); err != nil {
			logrus.WithError(err).Warn("order grpc close failed")
		}
	})
	orderAdapter := grpcclient.NewOrderClient(orderRPC)

	// --- RabbitMQ ------------------------------------------------------------
	amqpCh, closeAMQP, err := broker.Connect(
		viper.GetString("rabbitmq.user"),
		viper.GetString("rabbitmq.password"),
		viper.GetString("rabbitmq.host"),
		viper.GetString("rabbitmq.port"),
	)
	if err != nil {
		deps.Close()
		return nil, fmt.Errorf("rabbitmq connect: %w", err)
	}
	deps.cleanupFns = append(deps.cleanupFns, func() {
		_ = amqpCh.Close()
		if err := closeAMQP(); err != nil {
			logrus.WithError(err).Warn("rabbitmq close failed")
		}
	})
	deps.Probes.Register("rabbitmq", func(_ context.Context) error {
		if amqpCh.IsClosed() {
			return fmt.Errorf("rabbitmq channel closed")
		}
		return nil
	})

	// --- Application wiring --------------------------------------------------
	cookDuration := viper.GetDuration("kitchen.cook-duration")
	if cookDuration <= 0 {
		cookDuration = 5 * time.Second
	}
	cookHandler := command.NewHandler(command.SleepCooker{Duration: cookDuration}, orderAdapter)

	deps.App = app.Application{CookOrder: cookHandler}

	consumer, err := messaging.NewOrderPaidConsumer(deps.App, amqpCh, messaging.ConsumerConfig{
		// Budget = 2x cook duration to leave room for downstream gRPC calls
		// while still bounding pathological cases.
		HandleTimeout:   2*cookDuration + 10*time.Second,
		Idempotency:     broker.NewInMemoryIdempotencyStore(),
		DedupeRetention: 24 * time.Hour,
	})
	if err != nil {
		deps.Close()
		return nil, fmt.Errorf("order.paid consumer: %w", err)
	}
	deps.Consumer = consumer

	return deps, nil
}
