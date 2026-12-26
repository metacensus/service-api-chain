package ledger_test

import (
	"fmt"
	"slices"
	"testing"
	"time"

	v1 "github.com/metacensus/library-api/go/metacensus/v1"
	"github.com/metacensus/library-api/go/signing"
	"github.com/metacensus/library-api/go/store"
	"github.com/metacensus/library-api/go/store/storetest"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/metacensus/service-api-chain/internal/ledger"
	"github.com/metacensus/service-api-chain/internal/ledger/memkv"
)

// enrolment drafts the enrolment of device onto owner's account, vouched for
// by voucher and proved by device.
func enrolment(t *testing.T, owner, voucher, device *person, id string, recorded time.Time) (*v1.KeySigned, *v1.Signature) {
	t.Helper()
	content := &v1.Key{PublicKey: device.PublicKey, CredentialId: "credential-of-" + device.KeyID, UserId: owner.user.GetId()}
	interp, sig := voucher.sign(t, content)
	_, possession := device.sign(t, content)
	return &v1.KeySigned{Id: id, Recorded: timestamppb.New(recorded), Content: content, Interpretation: interp, UserSignature: sig}, possession
}

func TestLedger_EnrollKey(t *testing.T) {
	ada, bob, phone, tablet := newPerson(t, "ada"), newPerson(t, "bob"), newPerson(t, "phone"), newPerson(t, "tablet")
	adaPhone, possession := enrolment(t, ada, ada, phone, store.NewID(store.KeyID), at.AsTime())
	adaTablet, tabletPossession := enrolment(t, ada, ada, tablet, store.NewID(store.KeyID), at.AsTime())
	bobTablet, bobPossession := enrolment(t, bob, bob, tablet, store.NewID(store.KeyID), at.AsTime())
	tabletOnPhonesID, tabletOnPhonesIDPossession := enrolment(t, ada, ada, tablet, adaPhone.GetId(), at.AsTime())
	notAKeyID, notAKeyIDPossession := enrolment(t, ada, ada, tablet, store.NewID(store.TopicID), at.AsTime())

	tests := []struct {
		name       string
		given      func(w *world)
		caller     *person
		record     *v1.KeySigned
		possession *v1.Signature
		want       store.Kind
		then       func(t *testing.T, w *world)
	}{
		{name: "error - id of another kind", caller: ada, record: notAKeyID, possession: notAKeyIDPossession, want: store.InvalidContent},
		{
			name: "error - id held by another enrolment", caller: ada, record: tabletOnPhonesID, possession: tabletOnPhonesIDPossession, want: store.AlreadyExists,
			given: func(w *world) {
				w.must(func(s store.Store) error { return s.EnrollKey(ctx, ada.user.GetId(), adaPhone, possession) })
			},
		},
		{
			name: "error - id held by another account's enrolment", caller: bob, record: bobTablet, possession: bobPossession, want: store.AlreadyExists,
			given: func(w *world) {
				held := proto.Clone(adaPhone).(*v1.KeySigned)
				held.Id = bobTablet.GetId()
				w.must(func(s store.Store) error { return s.EnrollKey(ctx, ada.user.GetId(), held, possession) })
			},
		},
		{
			name: "success - binds the key in the registry beside the sign-up keys", caller: ada, record: adaPhone, possession: possession,
			then: func(t *testing.T, w *world) {
				assertRaw(t, w.raw("key", phone.KeyID), fmt.Sprintf(`{"owner":%q,"publicKey":%q}`, ada.user.GetId(), phone.PublicKey))
				assertRaw(t, w.raw("key", ada.KeyID), fmt.Sprintf(`{"owner":%q,"publicKey":%q}`, ada.user.GetId(), ada.PublicKey))
				assertRaw(t, w.raw("enrolled", ada.user.GetId(), adaPhone.GetId()), string(canonical(t, adaPhone)))
			},
		},
		{
			name: "success - a key the first enrolled key vouches for", caller: ada, record: adaTablet, possession: tabletPossession,
			given: func(w *world) {
				w.must(func(s store.Store) error { return s.EnrollKey(ctx, ada.user.GetId(), adaPhone, possession) })
			},
			then: func(t *testing.T, w *world) {
				var keys []*v1.KeySigned
				w.must(func(s store.Store) (err error) { keys, err = s.ListKeys(ctx, ada.user.GetId()); return err })
				if len(keys) != 2 {
					t.Fatalf("listed %d keys, want 2", len(keys))
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t)
			w.enroll(ada)
			w.enroll(bob)
			if tt.given != nil {
				tt.given(w)
			}
			err := w.invoke(func(s store.Store) error {
				return s.EnrollKey(ctx, tt.caller.user.GetId(), tt.record, tt.possession)
			})
			assertKind(t, err, tt.want)
			if tt.then != nil {
				tt.then(t, w)
			}
		})
	}
}

// A key enrolled at once logs in, and signs, as its account.
func TestLedger_EnrollKeyResolves(t *testing.T) {
	ada, phone := newPerson(t, "ada"), newPerson(t, "phone")
	record, possession := enrolment(t, ada, ada, phone, store.NewID(store.KeyID), at.AsTime())
	w := newWorld(t)
	w.enroll(ada)
	w.must(func(s store.Store) error { return s.EnrollKey(ctx, ada.user.GetId(), record, possession) })

	challenge := []byte("login challenge")
	assertion := phone.Assert(t, signing.TypeGet, storetest.Origin, challenge, signing.FlagUP|signing.FlagUV)
	var got string
	err := w.state.Invoke(func(tx *memkv.Tx) (err error) {
		got, err = ledger.New(tx, ledger.Local(tx), policy).Authenticate(ctx, []string{phone.KeyID}, challenge, assertion)
		return err
	})
	assertKind(t, err, "")
	if got != ada.user.GetId() {
		t.Errorf("Authenticate = %q, want %q", got, ada.user.GetId())
	}

	topic := phone.topic(t, store.NewID(store.TopicID))
	topic.AuthorId = ada.user.GetId()
	w.must(func(s store.Store) error { return s.CreateTopic(ctx, ada.user.GetId(), topic) })
}

func TestLedger_ListKeys(t *testing.T) {
	ada, phone, tablet := newPerson(t, "ada"), newPerson(t, "phone"), newPerson(t, "tablet")
	earlier, later := at.AsTime(), at.AsTime().Add(time.Second)
	// The ids sort against the order the keys were recorded in.
	first, second := store.NewID(store.KeyID), store.NewID(store.KeyID)
	recordedLater, laterPossession := enrolment(t, ada, ada, phone, first, later)
	recordedEarlier, earlierPossession := enrolment(t, ada, ada, tablet, second, earlier)

	tests := []struct {
		name   string
		userID string
		want   []*v1.KeySigned
		kind   store.Kind
	}{
		{name: "error - id the world state cannot hold", userID: unholdable, kind: store.InvalidContent},
		{name: "success - no user", userID: ""},
		{name: "success - oldest recorded first", userID: ada.user.GetId(), want: []*v1.KeySigned{recordedEarlier, recordedLater}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t)
			w.enroll(ada)
			w.must(func(s store.Store) error {
				return s.EnrollKey(ctx, ada.user.GetId(), recordedLater, laterPossession)
			})
			w.must(func(s store.Store) error {
				return s.EnrollKey(ctx, ada.user.GetId(), recordedEarlier, earlierPossession)
			})
			var got []*v1.KeySigned
			err := w.invoke(func(s store.Store) (err error) { got, err = s.ListKeys(ctx, tt.userID); return err })
			assertKind(t, err, tt.kind)
			ids := func(ks []*v1.KeySigned) []string {
				return slices.Collect(func(yield func(string) bool) {
					for _, k := range ks {
						if !yield(k.GetId()) {
							return
						}
					}
				})
			}
			if !slices.Equal(ids(got), ids(tt.want)) {
				t.Errorf("listed %v, want %v", ids(got), ids(tt.want))
			}
		})
	}
}

// revocationOf drafts the revocation of keys on owner's account, signed by
// signer and recorded at recorded.
func revocationOf(t *testing.T, owner, signer *person, recorded time.Time, keys ...*person) *v1.KeyRevocationSigned {
	t.Helper()
	content := &v1.KeyRevocation{UserId: owner.user.GetId()}
	for _, k := range keys {
		content.KeyIds = append(content.KeyIds, k.KeyID)
	}
	interp, sig := signer.SignAt(t, storetest.Origin, content, recorded)
	return &v1.KeyRevocationSigned{Id: store.NewID(store.KeyRevocationID), Recorded: timestamppb.New(recorded), Content: content, Interpretation: interp, UserSignature: sig}
}

// A revocation marks each named key's binding with its recorded, beside the
// record and its id's owner, in bytes every endorsing peer writes alike. None
// is recorded at the zero time, which Key.Revoked reads as live.
func TestLedger_CreateKeyRevocation(t *testing.T) {
	ada, phone, tablet := newPerson(t, "ada"), newPerson(t, "phone"), newPerson(t, "tablet")
	tests := []struct {
		name     string
		recorded time.Time
		want     store.Kind
		then     func(t *testing.T, w *world, revocation *v1.KeyRevocationSigned)
	}{
		{
			name: "error - recorded at the zero time", recorded: time.Time{}, want: store.InvalidContent,
			then: func(t *testing.T, w *world, _ *v1.KeyRevocationSigned) {
				assertRaw(t, w.raw("key", phone.KeyID), fmt.Sprintf(`{"owner":%q,"publicKey":%q}`, ada.user.GetId(), phone.PublicKey))
			},
		},
		{
			name: "success - marks the named key, and stores the record and its id", recorded: at.AsTime(),
			then: func(t *testing.T, w *world, revocation *v1.KeyRevocationSigned) {
				assertRaw(t, w.raw("key", phone.KeyID), fmt.Sprintf(`{"owner":%q,"publicKey":%q,"revoked":%q}`, ada.user.GetId(), phone.PublicKey, at.AsTime().Format(time.RFC3339Nano)))
				assertRaw(t, w.raw("key", ada.KeyID), fmt.Sprintf(`{"owner":%q,"publicKey":%q}`, ada.user.GetId(), ada.PublicKey))
				assertRaw(t, w.raw("revocation", ada.user.GetId(), revocation.GetId()), string(canonical(t, revocation)))
				assertRaw(t, w.raw("revocationby", revocation.GetId()), fmt.Sprintf(`{"id":%q}`, ada.user.GetId()))
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t)
			w.enroll(ada)
			for _, device := range []*person{phone, tablet} {
				record, possession := enrolment(t, ada, ada, device, store.NewID(store.KeyID), at.AsTime())
				w.must(func(s store.Store) error { return s.EnrollKey(ctx, ada.user.GetId(), record, possession) })
			}
			revocation := revocationOf(t, ada, ada, tt.recorded, phone)
			err := w.invoke(func(s store.Store) error {
				return s.CreateKeyRevocation(ctx, ada.user.GetId(), revocation)
			})
			assertKind(t, err, tt.want)
			tt.then(t, w, revocation)
		})
	}
}

func TestLedger_ListCredentials(t *testing.T) {
	ada, phone, tablet := newPerson(t, "ada"), newPerson(t, "phone"), newPerson(t, "tablet")
	adaPhone, phonePossession := enrolment(t, ada, ada, phone, store.NewID(store.KeyID), at.AsTime())
	adaTablet, tabletPossession := enrolment(t, ada, ada, tablet, store.NewID(store.KeyID), at.AsTime().Add(time.Second))
	signUp := &v1.Credential{CredentialId: credentialID, KeyId: ada.KeyID}

	tests := []struct {
		name   string
		given  func(w *world)
		userID string
		want   *v1.CredentialList
		kind   store.Kind
	}{
		{name: "error - an unknown id", userID: store.NewID(store.UserID), kind: store.NotFound},
		{
			name: "success - an account lists its sign-up credential under its handle", userID: ada.user.GetId(),
			given: func(w *world) { w.enroll(ada) },
			want:  &v1.CredentialList{Items: []*v1.Credential{signUp}, UserHandle: userHandle},
		},
		{
			name: "success - enrolled keys follow in recorded order", userID: ada.user.GetId(),
			given: func(w *world) {
				w.enroll(ada)
				// The later-recorded key is enrolled first.
				w.must(func(s store.Store) error { return s.EnrollKey(ctx, ada.user.GetId(), adaTablet, tabletPossession) })
				w.must(func(s store.Store) error { return s.EnrollKey(ctx, ada.user.GetId(), adaPhone, phonePossession) })
			},
			want: &v1.CredentialList{Items: []*v1.Credential{
				signUp,
				{CredentialId: adaPhone.GetContent().GetCredentialId(), KeyId: phone.KeyID},
				{CredentialId: adaTablet.GetContent().GetCredentialId(), KeyId: tablet.KeyID},
			}, UserHandle: userHandle},
		},
		{
			name: "success - a revoked enrolled key is left out", userID: ada.user.GetId(),
			given: func(w *world) {
				w.enroll(ada)
				w.must(func(s store.Store) error { return s.EnrollKey(ctx, ada.user.GetId(), adaPhone, phonePossession) })
				w.must(func(s store.Store) error { return s.EnrollKey(ctx, ada.user.GetId(), adaTablet, tabletPossession) })
				revocation := revocationOf(t, ada, ada, at.AsTime(), phone)
				w.must(func(s store.Store) error { return s.CreateKeyRevocation(ctx, ada.user.GetId(), revocation) })
			},
			want: &v1.CredentialList{Items: []*v1.Credential{
				signUp,
				{CredentialId: adaTablet.GetContent().GetCredentialId(), KeyId: tablet.KeyID},
			}, UserHandle: userHandle},
		},
		{
			name: "success - a revoked sign-up key is left out", userID: ada.user.GetId(),
			given: func(w *world) {
				w.enroll(ada)
				w.must(func(s store.Store) error { return s.EnrollKey(ctx, ada.user.GetId(), adaPhone, phonePossession) })
				w.must(func(s store.Store) error { return s.EnrollKey(ctx, ada.user.GetId(), adaTablet, tabletPossession) })
				revocation := revocationOf(t, ada, phone, at.AsTime(), ada)
				w.must(func(s store.Store) error { return s.CreateKeyRevocation(ctx, ada.user.GetId(), revocation) })
			},
			want: &v1.CredentialList{Items: []*v1.Credential{
				{CredentialId: adaPhone.GetContent().GetCredentialId(), KeyId: phone.KeyID},
				{CredentialId: adaTablet.GetContent().GetCredentialId(), KeyId: tablet.KeyID},
			}, UserHandle: userHandle},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t)
			if tt.given != nil {
				tt.given(w)
			}
			var got *v1.CredentialList
			err := w.invoke(func(s store.Store) (err error) {
				got, err = s.(accounts).ListCredentials(ctx, tt.userID)
				return err
			})
			assertKind(t, err, tt.kind)
			if tt.kind == "" && !proto.Equal(got, tt.want) {
				t.Errorf("listed %v, want %v", got, tt.want)
			}
		})
	}
}
