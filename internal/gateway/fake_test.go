package gateway

import (
	"context"

	v1 "github.com/metacensus/library-api/go/metacensus/v1"
	"github.com/metacensus/library-api/go/store"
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

// accounts is the store's account methods, called on it until store.Store
// declares them.
type accounts interface {
	CreateAccount(ctx context.Context, record *v1.UserSigned, publicKey, credentialID, userHandle string) error
	ListCredentials(ctx context.Context, userID string) (*v1.CredentialList, error)
}

// createAccount signs record up on s with a passkey credential and user handle.
func createAccount(ctx context.Context, s any, record *v1.UserSigned, publicKey string) error {
	return s.(accounts).CreateAccount(ctx, record, publicKey, "Y3JlZGVudGlhbA", "aGFuZGxl")
}
