// Command service serves the MetaCensus API over a Fabric-backed store.Store.
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/metacensus/library-api/go/auth"
	"github.com/metacensus/library-api/go/kit"
	"github.com/metacensus/library-api/go/service"
	"github.com/metacensus/library-api/go/signing"
	"github.com/metacensus/library-api/go/store"

	"github.com/metacensus/service-api-chain/internal/config"
	"github.com/metacensus/service-api-chain/internal/gateway"
	"github.com/metacensus/service-api-chain/internal/keyrequests"
)

func main() {
	logger := kit.NewLogger(os.Stdout)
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

	st, unsigned, closeGateway, err := gateway.Connect(cfg.Fabric, nil)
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
	return serve(ctx, cfg, st, unsigned, logger)
}

// serve answers the API on cfg.Port, ready while st reaches its gateway.
func serve(ctx context.Context, cfg config.Service, st store.Store, unsigned store.Unsigned, logger *slog.Logger) error {
	return service.New(serviceConfig(st, unsigned, cfg, time.Now)).Serve(ctx, cfg.Port, logger, gateway.Ready(st))
}

// serviceConfig takes the unsigned store apart from the store, so the
// publication and paper routes are served whatever st is. It holds key
// requests in this process's memory, read against the clock the service stamps
// with and held to the policy the chaincode holds a user's signature to.
func serviceConfig(st store.Store, unsigned store.Unsigned, cfg config.Service, now func() time.Time) service.Config {
	return service.Config{
		Store:       st,
		Unsigned:    unsigned,
		Now:         now,
		KeyRequests: keyrequests.New(now, signing.ParticipantPolicy(cfg.AllowedOrigins...)),
		Sessions:    auth.NewMemorySessionsWith(auth.MemoryConfig{Now: now}),
		Challenges:  auth.NewMemoryChallenges(auth.ChallengeConfig{Now: now}),
		Ledger:      true,
	}
}
