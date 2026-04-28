package main

import (
	"context"
	"errors"
	"fmt"
	"os/signal"
	"syscall"
	"time"

	"github.com/Nicknamezz00/gorder-v2/common/config"
	"github.com/Nicknamezz00/gorder-v2/common/discovery"
	"github.com/Nicknamezz00/gorder-v2/common/genproto/stockpb"
	"github.com/Nicknamezz00/gorder-v2/common/logging"
	"github.com/Nicknamezz00/gorder-v2/common/metrics"
	"github.com/Nicknamezz00/gorder-v2/common/server"
	"github.com/Nicknamezz00/gorder-v2/common/tracing"
	"github.com/Nicknamezz00/gorder-v2/stock/app"
	"github.com/Nicknamezz00/gorder-v2/stock/app/query"
	"github.com/Nicknamezz00/gorder-v2/stock/infrastructure/persistence"
	"github.com/Nicknamezz00/gorder-v2/stock/infrastructure/persistent"
	"github.com/Nicknamezz00/gorder-v2/stock/infrastructure/redislock"
	"github.com/Nicknamezz00/gorder-v2/stock/infrastructure/stripeapi"
	"github.com/Nicknamezz00/gorder-v2/stock/ports"
	"github.com/sirupsen/logrus"
	"github.com/spf13/viper"
	"golang.org/x/sync/errgroup"
	"google.golang.org/grpc"
)

func init() {
	logging.Init()
}

func main() {
	if err := run(); err != nil {
		logrus.WithError(err).Fatal("stock service exited with error")
	}
}

func run() error {
	required := append(config.CommonRequirements(),
		config.Requirement{Key: "stock.service-name"},
		config.Requirement{Key: "stock.grpc-addr"},
		config.Requirement{Key: "stock.admin-addr"},
		config.Requirement{Key: "stock.server-to-run"},
		config.Requirement{Key: "mysql.user"},
		config.Requirement{Key: "mysql.password", Hint: "MYSQL_PASSWORD (Secret in prod)"},
		config.Requirement{Key: "mysql.host"},
		config.Requirement{Key: "mysql.port"},
		config.Requirement{Key: "mysql.dbname"},
		config.Requirement{Key: "stripe-key", Hint: "STRIPE_KEY (Secret)"},
	)
	if err := config.Validate(required); err != nil {
		return err
	}
	serviceName := viper.GetString("stock.service-name")
	serverType := viper.GetString("stock.server-to-run")
	if serverType != "grpc" {
		return fmt.Errorf("unsupported stock.server-to-run=%q (only grpc is implemented)", serverType)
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
		return server.RunGRPCServerWithContext(gctx, serviceName, func(s *grpc.Server) {
			stockpb.RegisterStockServiceServer(s, ports.NewGRPCServer(deps.App))
		})
	})
	g.Go(func() error {
		return server.RunAdminServer(gctx, server.AdminOptions{
			Addr:          viper.GetString("stock.admin-addr"),
			Probes:        deps.Probes,
			EnableMetrics: true,
		})
	})

	logrus.WithField("service", serviceName).Info("stock service started")

	if err := g.Wait(); err != nil && !errors.Is(err, context.Canceled) {
		return err
	}
	logrus.Info("stock service stopped gracefully")
	return nil
}

type dependencies struct {
	App        app.Application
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

	// --- Repository ----------------------------------------------------------
	// The MySQL adapter owns its own connection lifetime for now; a future
	// pass will surface Close so we can register a cleanup hook too.
	mysqlDB := persistent.NewMySQL()
	stockRepo := persistence.NewMySQLRepository(mysqlDB)

	// --- Outbound adapters ---------------------------------------------------
	priceLookup := stripeapi.NewPriceLookup(viper.GetString("stripe-key"))
	locker := redislock.NewLocker(5 * time.Minute)

	// --- Application wiring --------------------------------------------------
	logger := logrus.NewEntry(logrus.StandardLogger())
	metricsClient := metrics.NewClient(serviceName)

	deps.App = app.Application{
		Queries: app.Queries{
			CheckIfItemsInStock: query.NewCheckIfItemsInStockHandler(stockRepo, priceLookup, locker, logger, metricsClient),
			GetItems:            query.NewGetItemsHandler(stockRepo, logger, metricsClient),
		},
	}

	return deps, nil
}
