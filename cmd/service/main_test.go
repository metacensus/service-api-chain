package main

import (
	"context"
	"testing"
	"time"

	"github.com/metacensus/library-api/go/service"
	"github.com/metacensus/library-api/go/store"

	"github.com/metacensus/service-api-chain/internal/config"
)

func TestServiceConfig_KeyRequests(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	clock := func() time.Time { return now }
	cfg := serviceConfig(nil, nil, config.Service{AllowedOrigins: []string{"https://app.example"}}, clock)
	if cfg.KeyRequests == nil {
		t.Fatal("KeyRequests is nil: the key-request routes would answer 503")
	}
	if !cfg.Ledger {
		t.Fatal("Ledger is false: the healthcheck would say this server keeps no ledger")
	}
	if cfg.Sessions == nil || cfg.Challenges == nil {
		t.Fatal("Sessions or Challenges is nil: service.New would panic")
	}
	if cfg.Now == nil || !cfg.Now().Equal(now) {
		t.Fatal("Now is not the shared clock")
	}
	if _, err := cfg.KeyRequests.GetKeyRequest(context.Background(), "unknown"); err != store.NotFound {
		t.Fatalf("GetKeyRequest of an unknown id = %v, want NotFound", err)
	}
}

// stubStore stands for the Fabric store: the constructor only holds it.
type stubStore struct{ store.Store }

// TestServiceConfig_Valid holds serviceConfig to what library-api's server
// constructor requires, which it enforces by panicking at start.
func TestServiceConfig_Valid(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("service.New refused the config serviceConfig builds: %v", r)
		}
	}()
	cfg := serviceConfig(stubStore{}, nil, config.Service{AllowedOrigins: []string{"https://app.example"}}, time.Now)
	service.New(cfg)
}
