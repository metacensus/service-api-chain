package gateway

import (
	"context"
	"testing"

	v1 "github.com/metacensus/library-api/go/metacensus/v1"
	"github.com/metacensus/library-api/go/store"
	"github.com/metacensus/library-api/go/store/storetest"

	"github.com/metacensus/service-api-chain/internal/fabrictest"
)

type call struct {
	submit bool
	name   string
	args   [][]byte
}

type fakeContract struct {
	calls []call
	out   []byte
	err   error
}

func (f *fakeContract) Submit(_ context.Context, name string, args [][]byte) ([]byte, error) {
	f.calls = append(f.calls, call{submit: true, name: name, args: args})
	return f.out, f.err
}

func (f *fakeContract) Evaluate(_ context.Context, name string, args [][]byte) ([]byte, error) {
	f.calls = append(f.calls, call{name: name, args: args})
	return f.out, f.err
}

func storeOver(f *fakeContract) store.Store {
	return newStore(func(string) invoker { return f }, nil)
}

type fakeNetwork struct {
	contracts map[string]*fakeContract
	asked     []string
}

func (n *fakeNetwork) contract(channel string) invoker {
	n.asked = append(n.asked, channel)
	if c, ok := n.contracts[channel]; ok {
		return c
	}
	c := &fakeContract{}
	if n.contracts == nil {
		n.contracts = map[string]*fakeContract{}
	}
	n.contracts[channel] = c
	return c
}

// createAccount signs record up on s with a passkey credential and user handle.
func createAccount(ctx context.Context, s store.Store, record *v1.UserSigned, publicKey string) error {
	return s.CreateAccount(ctx, record, publicKey, "Y3JlZGVudGlhbA", "aGFuZGxl")
}

// enrollDevices binds each device to the account ownerID, vouched for by its
// sign-up key, owner.
func enrollDevices(t *testing.T, s store.Store, owner fabrictest.Person, ownerID string, devices ...fabrictest.Person) {
	t.Helper()
	for _, device := range devices {
		enrolled := &v1.Key{PublicKey: device.PublicKey, CredentialId: device.KeyID, UserId: ownerID}
		interp, sig := owner.Sign(t, storetest.Origin, enrolled)
		_, possession := device.Sign(t, storetest.Origin, enrolled)
		key := &v1.KeySigned{Id: store.NewID(store.KeyID), Recorded: sig.GetTime(), Content: enrolled, Interpretation: interp, UserSignature: sig}
		if err := s.EnrollKey(t.Context(), ownerID, key, possession); err != nil {
			t.Fatalf("EnrollKey: %v", err)
		}
	}
}

// revocationOf is owner's revocation of keys on the account ownerID.
func revocationOf(t *testing.T, owner fabrictest.Person, ownerID string, keys ...fabrictest.Person) *v1.KeyRevocationSigned {
	t.Helper()
	content := &v1.KeyRevocation{UserId: ownerID}
	for _, k := range keys {
		content.KeyIds = append(content.KeyIds, k.KeyID)
	}
	interp, sig := owner.Sign(t, storetest.Origin, content)
	return &v1.KeyRevocationSigned{Id: store.NewID(store.KeyRevocationID), Recorded: sig.GetTime(), Content: content, Interpretation: interp, UserSignature: sig}
}
