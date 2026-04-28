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
	"github.com/Nicknamezz00/gorder-v2/common/discovery"
	"github.com/Nicknamezz00/gorder-v2/common/genproto/orderpb"
	"github.com/Nicknamezz00/gorder-v2/common/logging"
	"github.com/Nicknamezz00/gorder-v2/common/metrics"
	"github.com/Nicknamezz00/gorder-v2/common/server"
	"github.com/Nicknamezz00/gorder-v2/common/tracing"
	"github.com/Nicknamezz00/gorder-v2/order/app"
	"github.com/Nicknamezz00/gorder-v2/order/app/command"
	"github.com/Nicknamezz00/gorder-v2/order/app/query"
	"github.com/Nicknamezz00/gorder-v2/order/infrastructure/grpcclient"
	"github.com/Nicknamezz00/gorder-v2/order/infrastructure/messaging"
	"github.com/Nicknamezz00/gorder-v2/order/infrastructure/persistence"
	"github.com/Nicknamezz00/gorder-v2/order/ports"
	"github.com/gin-gonic/gin"
	"github.com/sirupsen/logrus"
	"github.com/spf13/viper"
	"go.mongodb.org/mongo-driver/mongo"
	mongoopts "go.mongodb.org/mongo-driver/mongo/options"
	"go.mongodb.org/mongo-driver/mongo/readpref"
	"golang.org/x/sync/errgroup"
	"google.golang.org/grpc"
)

func init() {
	logging.Init()
}

func main() {
	if err := run(); err != nil {
		logrus.WithError(err).Fatal("order service exited with error")
	}
}

// run is the real entry point. Splitting it out from main() lets us return
// errors explicitly and keeps deferred cleanup effective (logrus.Fatal
// bypasses deferred calls).
func run() error {
	// Validate config early so downstream construction (mongo uri,
	// consul addr, rabbit connection) can assume non-empty inputs.
	required := append(config.CommonRequirements(),
		config.Requirement{Key: "order.service-name"},
		config.Requirement{Key: "order.http-addr"},
		config.Requirement{Key: "order.grpc-addr"},
		config.Requirement{Key: "order.success-url-template", Hint: "e.g. http://host/success?customerID=%s&orderID=%s"},
		config.Requirement{Key: "mongo.user"},
		config.Requirement{Key: "mongo.password", Hint: "MONGO_PASSWORD (Secret in prod)"},
		config.Requirement{Key: "mongo.host"},
		config.Requirement{Key: "mongo.port"},
		config.Requirement{Key: "mongo.db-name"},
		config.Requirement{Key: "mongo.coll-name"},
	)
	if err := config.Validate(required); err != nil {
		return err
	}
	serviceName := viper.GetString("order.service-name")

	// Root context tied to OS signals: cancelling it causes every server
	// below to shut down gracefully.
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

	// errgroup makes "first failure aborts the others" trivially composable.
	g, gctx := errgroup.WithContext(ctx)

	g.Go(func() error {
		return server.RunGRPCServerWithContext(gctx, serviceName, func(s *grpc.Server) {
			orderpb.RegisterOrderServiceServer(s, ports.NewGRPCServer(deps.App))
		})
	})

	g.Go(func() error {
		return server.RunHTTPServerWithOptions(gctx, serviceName, server.HTTPOptions{
			ShutdownTimeout: 20 * time.Second,
			Probes:          deps.Probes,
			EnableMetrics:   true,
		}, func(r *gin.Engine) {
			r.StaticFile("/success", "../../public/success.html")
			successURL := viper.GetString("order.success-url-template")
			ports.RegisterHandlersWithOptions(r, ports.NewHTTPServer(deps.App, successURL), ports.GinServerOptions{
				BaseURL: "/api",
			})
		})
	})

	g.Go(func() error {
		return deps.Consumer.Run(gctx)
	})
	g.Go(func() error {
		return deps.Relay.Run(gctx)
	})

	logrus.WithField("service", serviceName).Info("order service started")

	if err := g.Wait(); err != nil && !errors.Is(err, context.Canceled) {
		return err
	}
	logrus.Info("order service stopped gracefully")
	return nil
}

// dependencies bundles the long-lived resources the order service owns.
// Close is called in reverse-construction order.
type dependencies struct {
	App        app.Application
	Consumer   *messaging.OrderPaidConsumer
	Relay      *messaging.OutboxRelay
	Probes     *server.ProbeSet
	cleanupFns []func()
}

func (d *dependencies) Close() {
	// Iterate in reverse so cleanup mirrors construction.
	for i := len(d.cleanupFns) - 1; i >= 0; i-- {
		d.cleanupFns[i]()
	}
}

func buildDependencies(ctx context.Context, serviceName string) (*dependencies, error) {
	deps := &dependencies{Probes: server.NewProbeSet()}

	// --- Consul registration -------------------------------------------------
	deregister, err := discovery.RegisterToConsul(ctx, serviceName)
	if err != nil {
		return nil, fmt.Errorf("register consul: %w", err)
	}
	deps.cleanupFns = append(deps.cleanupFns, func() {
		if err := deregister(); err != nil {
			logrus.WithError(err).Warn("consul deregister failed")
		}
	})

	// --- Stock gRPC client ---------------------------------------------------
	stockRPC, closeStock, err := grpcClient.NewStockGRPCClient(ctx)
	if err != nil {
		deps.Close()
		return nil, fmt.Errorf("stock grpc client: %w", err)
	}
	deps.cleanupFns = append(deps.cleanupFns, func() {
		if err := closeStock(); err != nil {
			logrus.WithError(err).Warn("stock grpc close failed")
		}
	})
	stockAdapter := grpcclient.NewStockClient(stockRPC)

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
	// Readiness: RabbitMQ channel should be alive. We treat a closed
	// NotifyClose channel as unhealthy — best-effort; a full probe would
	// need a round-trip to the broker.
	deps.Probes.Register("rabbitmq", func(_ context.Context) error {
		if amqpCh.IsClosed() {
			return fmt.Errorf("rabbitmq channel closed")
		}
		return nil
	})

	publisher, err := messaging.NewRabbitMQPublisher(amqpCh)
	if err != nil {
		deps.Close()
		return nil, fmt.Errorf("rabbitmq publisher: %w", err)
	}

	// --- MongoDB -------------------------------------------------------------
	mongoClient, err := newMongoClient(ctx)
	if err != nil {
		deps.Close()
		return nil, fmt.Errorf("mongo connect: %w", err)
	}
	deps.cleanupFns = append(deps.cleanupFns, func() {
		disconnectCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := mongoClient.Disconnect(disconnectCtx); err != nil {
			logrus.WithError(err).Warn("mongo disconnect failed")
		}
	})
	deps.Probes.Register("mongo", func(ctx context.Context) error {
		pingCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		return mongoClient.Ping(pingCtx, nil)
	})

	orderRepo := persistence.NewMongoOrderRepository(mongoClient, persistence.MongoConfig{
		Database:   viper.GetString("mongo.db-name"),
		Collection: viper.GetString("mongo.coll-name"),
	})
	// EnsureOutboxIndexes is safe to call repeatedly — if it fails we
	// do not refuse to start (indexes may already exist) but we do log
	// so operators can notice a permission problem.
	if err := orderRepo.EnsureOutboxIndexes(ctx); err != nil {
		logrus.WithError(err).Warn("ensure outbox indexes failed; relay may still work but unique constraints will not")
	}
	_ = publisher // retained as a fallback API; outbox relay is the primary delivery path

	// --- Application wiring --------------------------------------------------
	logger := logrus.NewEntry(logrus.StandardLogger())
	metricsClient := metrics.NewClient(serviceName)

	deps.App = app.Application{
		Commands: app.Commands{
			CreateOrder: command.NewCreateOrderHandler(orderRepo, stockAdapter, messaging.EncodeOrderCreated, logger, metricsClient),
			UpdateOrder: command.NewUpdateOrderHandler(orderRepo, logger, metricsClient),
		},
		Queries: app.Queries{
			GetCustomerOrder: query.NewGetCustomerOrderHandler(orderRepo, logger, metricsClient),
		},
	}

	consumer, err := messaging.NewOrderPaidConsumer(deps.App, amqpCh, messaging.ConsumerConfig{
		HandleTimeout: 30 * time.Second,
		// In-memory dedupe is acceptable for a single-replica
		// deployment; swap to a Redis / Mongo-backed store before
		// running multiple order pods. Memory cost is bounded by
		// DedupeRetention so ids don't leak forever.
		Idempotency:     broker.NewInMemoryIdempotencyStore(),
		DedupeRetention: 24 * time.Hour,
	})
	if err != nil {
		deps.Close()
		return nil, fmt.Errorf("order.paid consumer: %w", err)
	}
	deps.Consumer = consumer

	// The relay is an internal goroutine owned by the composition
	// root; surfacing it on the deps struct lets main start it in the
	// errgroup alongside the consumers.
	deps.Relay = messaging.NewOutboxRelay(orderRepo, amqpCh, messaging.OutboxRelayConfig{})

	return deps, nil
}

func newMongoClient(parent context.Context) (*mongo.Client, error) {
	uri := fmt.Sprintf(
		"mongodb://%s:%s@%s:%s",
		viper.GetString("mongo.user"),
		viper.GetString("mongo.password"),
		viper.GetString("mongo.host"),
		viper.GetString("mongo.port"),
	)
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	c, err := mongo.Connect(ctx, mongoopts.Client().ApplyURI(uri))
	if err != nil {
		return nil, err
	}
	if err := c.Ping(ctx, readpref.Primary()); err != nil {
		return nil, err
	}
	return c, nil
}
