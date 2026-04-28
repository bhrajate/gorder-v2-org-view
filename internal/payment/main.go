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
	"github.com/Nicknamezz00/gorder-v2/payment/app"
	"github.com/Nicknamezz00/gorder-v2/payment/app/command"
	"github.com/Nicknamezz00/gorder-v2/payment/app/ports"
	"github.com/Nicknamezz00/gorder-v2/payment/infrastructure/grpcclient"
	"github.com/Nicknamezz00/gorder-v2/payment/infrastructure/messaging"
	"github.com/Nicknamezz00/gorder-v2/payment/infrastructure/processor"
	httpports "github.com/Nicknamezz00/gorder-v2/payment/ports"
	"github.com/gin-gonic/gin"
	"github.com/sirupsen/logrus"
	"github.com/spf13/viper"
	"golang.org/x/sync/errgroup"
)

func init() {
	logging.Init()
}

func main() {
	if err := run(); err != nil {
		logrus.WithError(err).Fatal("payment service exited with error")
	}
}

func run() error {
	required := append(config.CommonRequirements(),
		config.Requirement{Key: "payment.service-name"},
		config.Requirement{Key: "payment.http-addr"},
		config.Requirement{Key: "payment.server-to-run"},
		config.Requirement{Key: "payment.success-url-template"},
	)
	if err := config.Validate(required); err != nil {
		return err
	}
	serviceName := viper.GetString("payment.service-name")
	serverType := viper.GetString("payment.server-to-run")
	if serverType != "http" {
		return fmt.Errorf("unsupported payment.server-to-run=%q (only http is implemented)", serverType)
	}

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

	deps, err := buildDependencies(ctx, serviceName)
	if err != nil {
		return fmt.Errorf("build dependencies: %w", err)
	}
	defer deps.Close()

	g, gctx := errgroup.WithContext(ctx)

	g.Go(func() error {
		return server.RunHTTPServerWithOptions(gctx, serviceName, server.HTTPOptions{
			ShutdownTimeout: 20 * time.Second,
			Probes:          deps.Probes,
			EnableMetrics:   true,
		}, func(r *gin.Engine) {
			deps.Webhook.RegisterRoutes(r)
		})
	})

	g.Go(func() error {
		return deps.Consumer.Run(gctx)
	})

	logrus.WithField("service", serviceName).Info("payment service started")

	if err := g.Wait(); err != nil && !errors.Is(err, context.Canceled) {
		return err
	}
	logrus.Info("payment service stopped gracefully")
	return nil
}

type dependencies struct {
	App        app.Application
	Consumer   *messaging.OrderCreatedConsumer
	Webhook    *httpports.WebhookHandler
	Probes     *server.ProbeSet
	cleanupFns []func()
}

func (d *dependencies) Close() {
	for i := len(d.cleanupFns) - 1; i >= 0; i-- {
		d.cleanupFns[i]()
	}
}

func buildDependencies(ctx context.Context, serviceName string) (*dependencies, error) {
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

	publisher, err := messaging.NewOrderPaidPublisher(amqpCh)
	if err != nil {
		deps.Close()
		return nil, fmt.Errorf("order.paid publisher: %w", err)
	}

	// --- Payment gateway -----------------------------------------------------
	var gateway ports.PaymentGateway
	if key := viper.GetString("stripe-key"); key != "" {
		gateway = processor.NewStripe(processor.StripeConfig{
			APIKey:     key,
			SuccessURL: viper.GetString("payment.success-url-template"),
		})
	} else {
		logrus.Warn("stripe-key is empty; falling back to in-memory payment gateway (not for production)")
		gateway = processor.NewInMemory()
	}

	// --- Application wiring --------------------------------------------------
	logger := logrus.NewEntry(logrus.StandardLogger())
	metricsClient := metrics.NewClient(serviceName)

	deps.App = app.Application{
		Commands: app.Commands{
			CreatePayment: command.NewCreatePaymentHandler(gateway, orderAdapter, logger, metricsClient),
		},
	}

	consumer, err := messaging.NewOrderCreatedConsumer(deps.App, amqpCh, messaging.ConsumerConfig{
		HandleTimeout:   30 * time.Second,
		Idempotency:     broker.NewInMemoryIdempotencyStore(),
		DedupeRetention: 24 * time.Hour,
	})
	if err != nil {
		deps.Close()
		return nil, fmt.Errorf("order.created consumer: %w", err)
	}
	deps.Consumer = consumer

	deps.Webhook = httpports.NewWebhookHandler(httpports.StripeWebhookConfig{
		EndpointSecret: viper.GetString("endpoint-stripe-secret"),
		MaxBodyBytes:   64 * 1024,
	}, publisher)

	return deps, nil
}
