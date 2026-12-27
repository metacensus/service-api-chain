package ledger_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/metacensus/library-api/go/store"

	"github.com/metacensus/service-api-chain/internal/ledger"
	"github.com/metacensus/service-api-chain/internal/ledger/memkv"
)

// An authorization is kept under its record's digest, naming the key, only
// while that key is live and callerID's.
func TestLedger_AuthorizeWrite(t *testing.T) {
	ada, bob, phone, tablet := newPerson(t, "ada"), newPerson(t, "bob"), newPerson(t, "phone"), newPerson(t, "tablet")
	topic := ada.topic(t, store.NewID(store.TopicID))
	digest, err := ledger.Digest(topic)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name   string
		caller *person
		keyID  string
		digest string
		want   store.Kind
	}{
		{name: "success - a live key of the caller", caller: ada, keyID: ada.KeyID, digest: digest},
		{name: "error - a key no account holds is Unauthenticated", caller: ada, keyID: "nobody", digest: digest, want: store.Unauthenticated},
		{name: "error - a key of another account is Unauthenticated", caller: ada, keyID: bob.KeyID, digest: digest, want: store.Unauthenticated},
		{name: "error - a revoked key is Unauthenticated", caller: ada, keyID: phone.KeyID, digest: digest, want: store.Unauthenticated},
		{name: "error - a digest that is not lowercase hex SHA-256 is InvalidContent", caller: ada, keyID: ada.KeyID, digest: strings.ToUpper(digest), want: store.InvalidContent},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t)
			w.enroll(ada)
			w.enroll(bob)
			for _, device := range []*person{phone, tablet} {
				record, possession := enrolment(t, ada, ada, device, store.NewID(store.KeyID), at.AsTime())
				w.must(func(s store.Store) error { return s.EnrollKey(ctx, ada.user.GetId(), record, possession) })
			}
			w.must(func(s store.Store) error {
				return s.CreateKeyRevocation(ctx, ada.user.GetId(), revocationOf(t, ada, ada, at.AsTime(), phone))
			})
			err := w.state.Invoke(func(tx *memkv.Tx) error {
				return ledger.New(tx, ledger.Local(tx), policy).AuthorizeWrite(ctx, tt.caller.user.GetId(), tt.keyID, tt.digest)
			})
			assertKind(t, err, tt.want)
			if tt.want == "" {
				assertRaw(t, w.raw("authorization", digest), fmt.Sprintf(`{"keyId":%q}`, ada.KeyID))
			} else if b := w.raw("authorization", digest); b != nil {
				t.Errorf("a refused authorization is stored: %s", b)
			}
		})
	}
}

// A signed topic write lands only under an authorization of that record by
// its signing key, and a live check refuses a key the peer sees revoked.
func TestLedger_AuthorizationRequired(t *testing.T) {
	ada, phone, tablet := newPerson(t, "ada"), newPerson(t, "phone"), newPerson(t, "tablet")
	caller := ada.user.GetId()
	tests := []struct {
		name string
		// prepare commits what the write finds, given the record it writes.
		prepare func(t *testing.T, w *world, rec signed)
		signer  *person
		want    store.Kind
	}{
		{name: "success - authorized by its signing key", signer: ada,
			prepare: func(t *testing.T, w *world, rec signed) { mustAuthorize(t, w.authorize(caller, rec)) }},
		{name: "error - no authorization is Unauthenticated", signer: ada,
			prepare: func(*testing.T, *world, signed) {}, want: store.Unauthenticated},
		{name: "error - an authorization naming another key of the caller is Unauthenticated", signer: ada,
			prepare: func(t *testing.T, w *world, rec signed) { mustAuthorize(t, w.authorizeBy(caller, tablet.KeyID, rec)) },
			want:    store.Unauthenticated},
		{name: "error - an authorization of another record is Unauthenticated", signer: ada,
			prepare: func(t *testing.T, w *world, _ signed) {
				mustAuthorize(t, w.authorize(caller, ada.topic(t, store.NewID(store.TopicID))))
			},
			want: store.Unauthenticated},
		{name: "error - a key revoked after its authorization is Unauthenticated where the revocation is seen", signer: phone,
			prepare: func(t *testing.T, w *world, rec signed) {
				mustAuthorize(t, w.authorize(caller, rec))
				w.must(func(s store.Store) error {
					return s.CreateKeyRevocation(ctx, caller, revocationOf(t, ada, ada, at.AsTime(), phone))
				})
			},
			want: store.Unauthenticated},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t)
			w.enroll(ada)
			for _, device := range []*person{phone, tablet} {
				record, possession := enrolment(t, ada, ada, device, store.NewID(store.KeyID), at.AsTime())
				w.must(func(s store.Store) error { return s.EnrollKey(ctx, caller, record, possession) })
			}
			topic := tt.signer.topic(t, store.NewID(store.TopicID))
			topic.AuthorId = caller
			tt.prepare(t, w, topic)
			err := w.bare(func(s store.Store) error { return s.CreateTopic(ctx, caller, topic) })
			assertKind(t, err, tt.want)
		})
	}
}

func mustAuthorize(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("authorize: %v", err)
	}
}
