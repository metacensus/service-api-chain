package ledger_test

import (
	"testing"

	"github.com/metacensus/library-api/go/signing"
	"github.com/metacensus/library-api/go/store"
	"github.com/metacensus/library-api/go/store/storetest"

	"github.com/metacensus/service-api-chain/internal/ledger"
	"github.com/metacensus/service-api-chain/internal/ledger/memkv"
)

func TestLedger_Authenticate(t *testing.T) {
	ada, bob, stranger := newPerson(t, "ada"), newPerson(t, "bob"), newPerson(t, "eve")
	challenge, other := []byte("login challenge"), []byte("another challenge")
	const verified = signing.FlagUP | signing.FlagUV

	tests := []struct {
		name      string
		keyIDs    []string
		signer    *person
		challenge []byte // what the signer signs
		origin    string
		flags     byte
		want      string
		wantKind  store.Kind
	}{
		{name: "error - empty key list", signer: ada, challenge: challenge, origin: storetest.Origin, flags: verified, wantKind: store.Unauthenticated},
		{name: "error - unknown key", keyIDs: []string{stranger.KeyID}, signer: stranger, challenge: challenge, origin: storetest.Origin, flags: verified, wantKind: store.Unauthenticated},
		{name: "error - key id the world state cannot hold", keyIDs: []string{unholdable}, signer: ada, challenge: challenge, origin: storetest.Origin, flags: verified, wantKind: store.Unauthenticated},
		{name: "error - wrong challenge", keyIDs: []string{ada.KeyID}, signer: ada, challenge: other, origin: storetest.Origin, flags: verified, wantKind: store.Unauthenticated},
		{name: "error - wrong origin", keyIDs: []string{ada.KeyID}, signer: ada, challenge: challenge, origin: "https://other.invalid", flags: verified, wantKind: store.Unauthenticated},
		{name: "error - no user verification", keyIDs: []string{ada.KeyID}, signer: ada, challenge: challenge, origin: storetest.Origin, flags: signing.FlagUP, wantKind: store.Unauthenticated},
		{name: "error - signed by another enrolled key", keyIDs: []string{ada.KeyID}, signer: bob, challenge: challenge, origin: storetest.Origin, flags: verified, wantKind: store.Unauthenticated},
		{name: "success - enrolled key", keyIDs: []string{ada.KeyID}, signer: ada, challenge: challenge, origin: storetest.Origin, flags: verified, want: ada.user.GetId()},
		{name: "success - the second of two ids is enrolled", keyIDs: []string{stranger.KeyID, bob.KeyID}, signer: bob, challenge: challenge, origin: storetest.Origin, flags: verified, want: bob.user.GetId()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t)
			w.enroll(ada)
			w.enroll(bob)
			assertion := tt.signer.Assert(t, tt.origin, tt.challenge, tt.flags)
			var got string
			err := w.state.Invoke(func(tx *memkv.Tx) (err error) {
				got, err = ledger.New(tx, ledger.Local(tx), policy).Authenticate(ctx, tt.keyIDs, challenge, assertion)
				return err
			})
			assertKind(t, err, tt.wantKind)
			if got != tt.want {
				t.Errorf("user = %q, want %q", got, tt.want)
			}
		})
	}
}
