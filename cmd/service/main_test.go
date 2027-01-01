package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"testing"
	"time"

	"github.com/metacensus/library-api/go/service"
	"github.com/metacensus/library-api/go/store"
	"github.com/metacensus/library-api/go/store/storetest"

	"github.com/metacensus/service-api-chain/internal/config"
)

func TestServiceConfig_KeyRequests(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	clock := func() time.Time { return now }
	cfg := serviceConfig(nil, nil, config.Service{AllowedOrigins: []string{"https://" + rpID}}, clock)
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

	ctx := context.Background()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	req := storetest.KeyRequest(t, key, rpID, now, now.Add(time.Minute))
	if err := cfg.KeyRequests.CreateKeyRequest(ctx, store.KeyRequestCreate{Request: req, SessionVerifier: "verifier"}); err != nil {
		t.Fatalf("CreateKeyRequest = %v", err)
	}
	if _, err := cfg.KeyRequests.GetKeyRequest(ctx, req.GetId()); err != nil {
		t.Fatalf("GetKeyRequest before it expires = %v, want it live on the service clock", err)
	}
	now = now.Add(2 * time.Minute)
	if _, err := cfg.KeyRequests.GetKeyRequest(ctx, req.GetId()); err != store.NotFound {
		t.Fatalf("GetKeyRequest after it expires = %v, want NotFound on the service clock", err)
	}
}

// rpID is the domain the service config allows and a request's possession is
// signed from.
const rpID = "app.example"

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
