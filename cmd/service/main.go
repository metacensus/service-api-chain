// Command service serves the MetaCensus API over a Fabric-backed store.Store.
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/metacensus/library-api/go/service"
	"github.com/metacensus/library-api/go/signing"
	"github.com/metacensus/library-api/go/store"

	"github.com/metacensus/service-api-chain/internal/config"
	"github.com/metacensus/service-api-chain/internal/devicelinks"
	"github.com/metacensus/service-api-chain/internal/gateway"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(logger); err != nil {
		logger.Error("service stopped", slog.String("error", err.Error()))
		os.Exit(1)
	}
	logger.Info("stopped cleanly")
}

func run(logger *slog.Logger) error {
	cfg, err := config.LoadService(os.Getenv)
	if err != nil {
		return err
	}

	st, closeGateway, err := gateway.Connect(cfg.Fabric, nil)
	if err != nil {
		return err
	}
	defer func() {
		if err := closeGateway(); err != nil {
			logger.Warn("closing the gateway", slog.String("error", err.Error()))
		}
	}()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	return service.New(serviceConfig(st, cfg, time.Now)).Serve(ctx, cfg.Port, logger)
}

// serviceConfig holds device links in this process's memory, read against the
// clock the service stamps with and held to the policy the chaincode holds a
// user's signature to.
func serviceConfig(st store.Store, cfg config.Service, now func() time.Time) service.Config {
	return service.Config{
		Store:       st,
		Now:         now,
		DeviceLinks: devicelinks.New(now, signing.ParticipantPolicy(cfg.AllowedOrigins...)),
	}
}
