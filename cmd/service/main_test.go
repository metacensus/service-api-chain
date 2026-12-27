package main

import (
	"context"
	"testing"
	"time"

	v1 "github.com/metacensus/library-api/go/metacensus/v1"
	"github.com/metacensus/library-api/go/service"
	"github.com/metacensus/library-api/go/store"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/metacensus/service-api-chain/internal/config"
)

func TestServiceConfig_DeviceLinks(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	clock := func() time.Time { return now }
	cfg := serviceConfig(nil, nil, config.Service{AllowedOrigins: []string{"https://app.example"}}, clock)
	if cfg.DeviceLinks == nil {
		t.Fatal("DeviceLinks is nil: the device-link routes would answer 503")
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
	id := store.NewID(store.DeviceLinkID)
	link := &v1.DeviceLink{Id: id, Code: "ABCD-EFGH", Expires: timestamppb.New(now.Add(time.Second))}
	if err := cfg.DeviceLinks.CreateDeviceLink(ctx, link); err != nil {
		t.Fatalf("CreateDeviceLink: %v", err)
	}
	if _, err := cfg.DeviceLinks.GetDeviceLink(ctx, id); err != nil {
		t.Fatalf("GetDeviceLink before expiry: %v", err)
	}
	now = now.Add(2 * time.Second)
	if _, err := cfg.DeviceLinks.GetDeviceLink(ctx, id); err != store.NotFound {
		t.Fatalf("GetDeviceLink after the clock passes Expires = %v, want NotFound", err)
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
