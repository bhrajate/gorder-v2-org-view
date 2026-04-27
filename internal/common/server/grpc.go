package server

import (
	"context"
	"fmt"
	"net"

	grpc_logrus "github.com/grpc-ecosystem/go-grpc-middleware/logging/logrus"
	grpc_tags "github.com/grpc-ecosystem/go-grpc-middleware/tags"
	"github.com/sirupsen/logrus"
	"github.com/spf13/viper"
	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"google.golang.org/grpc"
)

func init() {
	logger := logrus.New()
	logger.SetLevel(logrus.WarnLevel)
	grpc_logrus.ReplaceGrpcLogger(logrus.NewEntry(logger))
}

// RunGRPCServer is the legacy entry point. Prefer RunGRPCServerWithContext
// for new code so the caller can drive a graceful shutdown.
func RunGRPCServer(serviceName string, registerServer func(server *grpc.Server)) {
	addr := viper.Sub(serviceName).GetString("grpc-addr")
	if addr == "" {
		addr = viper.GetString("fallback-grpc-addr")
	}
	RunGRPCServerOnAddr(addr, registerServer)
}

func RunGRPCServerOnAddr(addr string, registerServer func(server *grpc.Server)) {
	grpcServer := newGRPCServer()
	registerServer(grpcServer)

	listen, err := net.Listen("tcp", addr)
	if err != nil {
		logrus.Panic(err)
	}
	logrus.Infof("Starting gRPC server, Listening: %s", addr)
	if err := grpcServer.Serve(listen); err != nil {
		logrus.Panic(err)
	}
}

// RunGRPCServerWithContext starts a gRPC server that uses GracefulStop when
// ctx is cancelled. Returns nil on a clean stop.
func RunGRPCServerWithContext(
	ctx context.Context,
	serviceName string,
	registerServer func(server *grpc.Server),
) error {
	addr := viper.Sub(serviceName).GetString("grpc-addr")
	if addr == "" {
		addr = viper.GetString("fallback-grpc-addr")
	}
	if addr == "" {
		return fmt.Errorf("grpc-addr not configured for service %q", serviceName)
	}

	grpcServer := newGRPCServer()
	registerServer(grpcServer)

	listen, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("grpc listen %s: %w", addr, err)
	}

	errCh := make(chan error, 1)
	go func() {
		logrus.WithField("addr", addr).Info("grpc server listening")
		errCh <- grpcServer.Serve(listen)
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		logrus.WithField("addr", addr).Info("grpc server stopping")
		grpcServer.GracefulStop()
		return <-errCh
	}
}

func newGRPCServer() *grpc.Server {
	logrusEntry := logrus.NewEntry(logrus.StandardLogger())
	return grpc.NewServer(
		grpc.StatsHandler(otelgrpc.NewServerHandler()),
		grpc.ChainUnaryInterceptor(
			grpc_tags.UnaryServerInterceptor(grpc_tags.WithFieldExtractor(grpc_tags.CodeGenRequestFieldExtractor)),
			grpc_logrus.UnaryServerInterceptor(logrusEntry),
		),
		grpc.ChainStreamInterceptor(
			grpc_tags.StreamServerInterceptor(grpc_tags.WithFieldExtractor(grpc_tags.CodeGenRequestFieldExtractor)),
			grpc_logrus.StreamServerInterceptor(logrusEntry),
		),
	)
}
