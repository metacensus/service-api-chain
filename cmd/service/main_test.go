package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"testing"
	"time"

	v1 "github.com/metacensus/library-api/go/metacensus/v1"
	"github.com/metacensus/library-api/go/service"
	"github.com/metacensus/library-api/go/signing"
	"github.com/metacensus/library-api/go/store"
	"google.golang.org/protobuf/types/known/timestamppb"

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
	req := keyRequest(t, now, now.Add(time.Minute))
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

// keyRequest is a Pending request recorded at recorded and expiring at
// expires, its possession signed from rpID by a fresh key.
func keyRequest(t *testing.T, recorded, expires time.Time) *v1.KeyRequest {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	public, err := signing.EncodePublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	keyID, err := signing.KeyID(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	req := &v1.KeyRequest{
		Id:           "a-request",
		Recorded:     timestamppb.New(recorded),
		Expires:      timestamppb.New(expires),
		UserId:       store.NewID(store.UserID),
		PublicKey:    public,
		CredentialId: "Y3JlZGVudGlhbA",
		State:        v1.KeyRequest_Pending,
	}
	content := &v1.Key{PublicKey: req.GetPublicKey(), CredentialId: req.GetCredentialId(), UserId: req.GetUserId()}
	at := timestamppb.New(recorded)
	challenge, err := signing.UserChallenge(content, signing.Interpretation(content), keyID, at)
	if err != nil {
		t.Fatal(err)
	}
	assertion, err := signing.Assert(key, challenge, signing.AuthenticatorData(rpID, signing.FlagUP|signing.FlagUV), signing.ClientData{Type: signing.TypeGet, Origin: "https://" + rpID})
	if err != nil {
		t.Fatal(err)
	}
	req.Possession = &v1.KeyRequest_Possession{Assertion: assertion, Time: at}
	return req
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
