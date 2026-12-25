package devicelinks_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"testing"
	"time"

	v1 "github.com/metacensus/library-api/go/metacensus/v1"
	"github.com/metacensus/library-api/go/signing"
	"github.com/metacensus/library-api/go/store"
	"github.com/metacensus/library-api/go/store/storetest"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/metacensus/service-api-chain/internal/devicelinks"
)

var _ store.DeviceLinks = (*devicelinks.Store)(nil)

func TestStore_Conformance(t *testing.T) {
	storetest.RunDeviceLinks(t, storetest.DeviceLinksHarness{
		Open: func(*testing.T) store.DeviceLinks {
			return devicelinks.New(time.Now, signing.ParticipantPolicy(storetest.Origin))
		},
		Signatures: storetest.Hard,
		Concurrent: true,
	})
}

func TestStore_DeviceLinkHoldsKey(t *testing.T) {
	now := time.Now()
	held, heldID := aKey(t)
	_, otherID := aKey(t)

	tests := []struct {
		name    string
		expires time.Time
		keyIDs  []string
		want    bool
	}{
		{name: "a live link holds the key", expires: now.Add(time.Minute), keyIDs: []string{otherID, heldID}, want: true},
		{name: "no live link holds the key", expires: now.Add(time.Minute), keyIDs: []string{otherID}, want: false},
		{name: "the link holding the key has expired", expires: now, keyIDs: []string{heldID}, want: false},
		{name: "no key ids", expires: now.Add(time.Minute), keyIDs: nil, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clock := now.Add(-time.Second)
			s := devicelinks.New(func() time.Time { return clock }, signing.ParticipantPolicy(storetest.Origin))
			link := &v1.DeviceLink{
				Id:        store.NewID(store.DeviceLinkID),
				Code:      "BCDFGHJK",
				PublicKey: held,
				Expires:   timestamppb.New(tt.expires),
			}
			if err := s.CreateDeviceLink(t.Context(), link); err != nil {
				t.Fatalf("CreateDeviceLink: %v", err)
			}
			clock = now

			got, err := s.DeviceLinkHoldsKey(t.Context(), tt.keyIDs)
			if err != nil {
				t.Fatalf("DeviceLinkHoldsKey: %v", err)
			}
			if got != tt.want {
				t.Errorf("DeviceLinkHoldsKey = %v, want %v", got, tt.want)
			}
		})
	}
}

// aKey is a new P-256 public key, encoded as a link holds it, and its key_id.
func aKey(t *testing.T) (string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	public, err := signing.EncodePublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	id, err := signing.KeyID(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return public, id
}
