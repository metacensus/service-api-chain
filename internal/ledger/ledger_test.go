package ledger_test

import (
	"bytes"
	"context"
	"crypto/elliptic"
	"encoding/asn1"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"testing"
	"time"

	v1 "github.com/metacensus/library-api/go/metacensus/v1"
	"github.com/metacensus/library-api/go/signing"
	"github.com/metacensus/library-api/go/store"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/metacensus/service-api-chain/internal/ledger"
	"github.com/metacensus/service-api-chain/internal/ledger/memkv"
)

var ctx = context.Background()

// unholdable is an id no world state can hold in a composite key.
const unholdable = "bad\x00id"

func TestLedger_EnrollUser(t *testing.T) {
	ada := newPerson(t, "ada")
	nulUserID := newPerson(t, "nul")
	nulUserID.user.Id = unholdable
	topicKindID := newPerson(t, "carl")
	topicKindID.user.Id = store.NewID(store.TopicID)
	notV7 := newPerson(t, "dee")
	notV7.user.Id = "user:00000000-0000-4000-8000-000000000000"
	nulEmail := newPerson(t, "bob")
	nulEmail.user.Content.Email = "a\x00b@example.test"
	nulEmail.user.Interpretation, nulEmail.user.UserSignature = nulEmail.sign(t, nulEmail.user.Content)

	tests := []struct {
		name string
		who  *person
		want store.Kind
		then func(t *testing.T, w *world)
	}{
		{name: "error - email the world state cannot hold", who: nulEmail, want: store.InvalidContent},
		{name: "error - id the world state cannot hold", who: nulUserID, want: store.InvalidContent},
		{name: "error - id of another kind", who: topicKindID, want: store.InvalidContent},
		{name: "error - id that is not a UUIDv7", who: notV7, want: store.InvalidContent},
		{
			name: "success - stores the user as canonical JSON, the email and the key as JSON",
			who:  ada,
			then: func(t *testing.T, w *world) {
				id := ada.user.GetId()
				assertRaw(t, w.raw("user", id), string(canonical(t, ada.user)))
				assertRaw(t, w.raw("email", "ada@example.test"), fmt.Sprintf(`{"id":%q,"passwordHash":%q}`, id, ada.hash))
				assertRaw(t, w.raw("key", ada.KeyID), fmt.Sprintf(`{"owner":%q,"publicKey":%q}`, id, ada.PublicKey))
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t)
			err := w.invoke(func(s store.Store) error {
				return s.(userEnroller).EnrollUser(ctx, tt.who.user, tt.who.PublicKey, tt.who.hash)
			})
			assertKind(t, err, tt.want)
			if tt.then != nil {
				tt.then(t, w)
			}
		})
	}
}

// userEnroller is the ledger's EnrollUser, called on the ledger until it
// leaves store.Store.
type userEnroller interface {
	EnrollUser(ctx context.Context, record *v1.UserSigned, publicKey, passwordHash string) error
}

// userCreator is the ledger's CreateUser, called on the ledger until
// store.Store declares it.
type userCreator interface {
	CreateUser(ctx context.Context, record *v1.UserSigned, publicKey string) error
}

func TestLedger_CreateUser(t *testing.T) {
	ada := newPerson(t, "ada")
	nulUserID := newPerson(t, "nul")
	nulUserID.user.Id = unholdable
	again := newPerson(t, "again")
	again.user.Content.Email = ada.user.Content.Email
	again.user.Interpretation, again.user.UserSignature = again.sign(t, again.user.Content)

	tests := []struct {
		name string
		who  *person
		want store.Kind
		then func(t *testing.T, w *world)
	}{
		{name: "error - id the world state cannot hold", who: nulUserID, want: store.InvalidContent},
		{name: "error - email already held", who: again, want: store.AlreadyExists, then: func(t *testing.T, w *world) {
			w.enroll(ada)
		}},
		{
			name: "success - the email record holds the user's id alone",
			who:  ada,
			then: func(t *testing.T, w *world) {
				id := ada.user.GetId()
				assertRaw(t, w.raw("user", id), string(canonical(t, ada.user)))
				assertRaw(t, w.raw("email", "ada@example.test"), fmt.Sprintf(`{"id":%q}`, id))
				assertRaw(t, w.raw("key", ada.KeyID), fmt.Sprintf(`{"owner":%q,"publicKey":%q}`, id, ada.PublicKey))
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t)
			if tt.want == store.AlreadyExists {
				tt.then(t, w)
			}
			err := w.invoke(func(s store.Store) error { return s.(userCreator).CreateUser(ctx, tt.who.user, tt.who.PublicKey) })
			assertKind(t, err, tt.want)
			if tt.want == "" && tt.then != nil {
				tt.then(t, w)
			}
		})
	}
}

// A created user authenticates and writes as an enrolled one does.
func TestLedger_CreateUser_thenWrites(t *testing.T) {
	ada := newPerson(t, "ada")
	w := newWorld(t)
	w.must(func(s store.Store) error { return s.(userCreator).CreateUser(ctx, ada.user, ada.PublicKey) })
	w.must(func(s store.Store) error {
		return s.CreateTopic(ctx, ada.user.GetId(), ada.topic(t, store.NewID(store.TopicID)))
	})
	w.must(func(s store.Store) error {
		id, hash, err := s.(credentialer).Credential(ctx, "ada@example.test")
		if err != nil {
			return err
		}
		if id != ada.user.GetId() || hash != "" {
			return fmt.Errorf("Credential = (%q, %q); want (%q, no hash)", id, hash, ada.user.GetId())
		}
		return nil
	})
}

func TestLedger_Reads(t *testing.T) {
	tests := []struct {
		name string
		read func(s store.Store) error
	}{
		{name: "error - Credential email the world state cannot hold", read: func(s store.Store) error { _, _, err := s.(credentialer).Credential(ctx, unholdable); return err }},
		{name: "error - GetUser id the world state cannot hold", read: func(s store.Store) error { _, err := s.GetUser(ctx, unholdable); return err }},
		{name: "error - GetTopic id the world state cannot hold", read: func(s store.Store) error { _, err := s.GetTopic(ctx, unholdable); return err }},
		{name: "error - GetProp topic the world state cannot hold", read: func(s store.Store) error { _, err := s.GetProp(ctx, unholdable, "p"); return err }},
		{name: "error - GetProp prop the world state cannot hold", read: func(s store.Store) error { _, err := s.GetProp(ctx, "t", unholdable); return err }},
		{name: "error - ListProps topic the world state cannot hold", read: func(s store.Store) error { _, err := s.ListProps(ctx, unholdable); return err }},
		{name: "error - ListVotes prop the world state cannot hold", read: func(s store.Store) error { _, err := s.ListVotes(ctx, "t", unholdable); return err }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertKind(t, newWorld(t).invoke(tt.read), store.InvalidContent)
		})
	}
}

func TestLedger_Writes(t *testing.T) {
	ada := newPerson(t, "ada")
	caller := ada.user.GetId()
	topicID := store.NewID(store.TopicID)
	propID := store.NewID(store.PropID)
	forgedKeyID := ada.topic(t, topicID)
	forgedKeyID.UserSignature.KeyId = unholdable
	topic := ada.topic(t, topicID)
	// A caller who is not the author is Unauthenticated whatever else is wrong
	// with the record, so a malformed id must not mask it.
	badIDForeign := ada.topic(t, "not-an-id")

	tests := []struct {
		name string
		call func(w *world, s store.Store) error
		want store.Kind
		then func(t *testing.T, w *world)
	}{
		{
			name: "error - CreateTopic key_id the world state cannot hold is Unauthenticated",
			call: func(w *world, s store.Store) error { return s.CreateTopic(ctx, caller, forgedKeyID) },
			want: store.Unauthenticated,
		},
		{
			name: "error - CreateTopic by a caller who is not the author is Unauthenticated whatever the id",
			call: func(w *world, s store.Store) error {
				return s.CreateTopic(ctx, store.NewID(store.UserID), badIDForeign)
			},
			want: store.Unauthenticated,
		},
		{
			name: "error - CreateTopic id the world state cannot hold",
			call: func(w *world, s store.Store) error { return s.CreateTopic(ctx, caller, ada.topic(t, unholdable)) },
			want: store.InvalidContent,
		},
		{
			name: "error - CreateTopic author_id is not the caller",
			call: func(w *world, s store.Store) error {
				rec := ada.topic(t, store.NewID(store.TopicID))
				rec.AuthorId = store.NewID(store.UserID)
				return s.CreateTopic(ctx, caller, rec)
			},
			want: store.InvalidContent,
		},
		{
			name: "error - CreateTopic id that is not a topic id",
			call: func(w *world, s store.Store) error { return s.CreateTopic(ctx, caller, ada.topic(t, "t")) },
			want: store.InvalidContent,
		},
		{
			name: "error - CreateTopic id of another kind",
			call: func(w *world, s store.Store) error {
				return s.CreateTopic(ctx, caller, ada.topic(t, store.NewID(store.PropID)))
			},
			want: store.InvalidContent,
		},
		{
			name: "error - CreateProp by a caller who is not the author is Unauthenticated whatever the id",
			call: func(w *world, s store.Store) error {
				w.topic(ada, topicID)
				return s.CreateProp(ctx, store.NewID(store.UserID), ada.prop(t, topicID, "not-an-id"))
			},
			want: store.Unauthenticated,
		},
		{
			name: "error - CreateProp id that is not a prop id",
			call: func(w *world, s store.Store) error {
				w.topic(ada, topicID)
				return s.CreateProp(ctx, caller, ada.prop(t, topicID, "p"))
			},
			want: store.InvalidContent,
		},
		{
			name: "error - CreateProp id of another kind",
			call: func(w *world, s store.Store) error {
				w.topic(ada, topicID)
				return s.CreateProp(ctx, caller, ada.prop(t, topicID, store.NewID(store.TopicID)))
			},
			want: store.InvalidContent,
		},
		{
			name: "error - CreateProp topic id the world state cannot hold",
			call: func(w *world, s store.Store) error { return s.CreateProp(ctx, caller, ada.prop(t, unholdable, propID)) },
			want: store.InvalidContent,
		},
		{
			name: "error - CreateProp id the world state cannot hold",
			call: func(w *world, s store.Store) error {
				w.topic(ada, topicID)
				return s.CreateProp(ctx, caller, ada.prop(t, topicID, unholdable))
			},
			want: store.InvalidContent,
		},
		{
			name: "error - SetVote topic the world state cannot hold",
			call: func(w *world, s store.Store) error {
				return s.SetVote(ctx, caller, ada.vote(t, unholdable, propID, v1.Vote_For))
			},
			want: store.InvalidContent,
		},
		{
			name: "success - CreateTopic stores canonical JSON",
			call: func(w *world, s store.Store) error { return s.CreateTopic(ctx, caller, topic) },
			then: func(t *testing.T, w *world) { assertRaw(t, w.raw("topic", topicID), string(canonical(t, topic))) },
		},
		{
			name: "success - CreateProp is stored under (topic, prop)",
			call: func(w *world, s store.Store) error {
				w.topic(ada, topicID)
				return s.CreateProp(ctx, caller, ada.prop(t, topicID, propID))
			},
			then: func(t *testing.T, w *world) {
				if w.raw("prop", topicID, propID) == nil {
					t.Error("prop not stored under (topic, prop)")
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t)
			w.enroll(ada)
			err := w.invoke(func(s store.Store) error { return tt.call(w, s) })
			assertKind(t, err, tt.want)
			if tt.then != nil {
				tt.then(t, w)
			}
		})
	}
}

func TestLedger_PropAdmission(t *testing.T) {
	ada, bob, eve := newPerson(t, "ada"), newPerson(t, "bob"), newPerson(t, "eve")
	topicID := store.NewID(store.TopicID)
	target := func(id string) *v1.PropTarget { return &v1.PropTarget{UserId: id} }
	admit := func(tgt *v1.PropTarget) *v1.Prop {
		return &v1.Prop{TopicId: topicID, Type: v1.Prop_UserAdmit, Description: "admit", Target: tgt}
	}
	expulse := func(tgt *v1.PropTarget) *v1.Prop {
		return &v1.Prop{TopicId: topicID, Type: v1.Prop_UserExpulse, Description: "expulse", Target: tgt}
	}
	tests := []struct {
		name    string
		content *v1.Prop
		author  string // overrides author_id when set
		want    store.Kind
	}{
		{name: "success - UserAdmit names an enrolled user who is not a member", content: admit(target(bob.user.GetId()))},
		{name: "success - UserExpulse names the founder", content: expulse(target(ada.user.GetId()))},
		{name: "error - author_id is not the caller", content: &v1.Prop{TopicId: topicID, Type: v1.Prop_Statement}, author: bob.user.GetId(), want: store.InvalidContent},
		{name: "error - author_id is unset", content: &v1.Prop{TopicId: topicID, Type: v1.Prop_Statement}, author: "-", want: store.InvalidContent},
		{name: "error - UserAdmit without a target", content: admit(nil), want: store.InvalidContent},
		{name: "error - UserAdmit with an empty target", content: admit(target("")), want: store.InvalidContent},
		{name: "error - UserAdmit names no enrolled user", content: admit(target(eve.user.GetId())), want: store.InvalidContent},
		{name: "error - UserAdmit names a member", content: admit(target(ada.user.GetId())), want: store.InvalidContent},
		{name: "error - UserExpulse without a target", content: expulse(nil), want: store.InvalidContent},
		{name: "error - UserExpulse with an empty target", content: expulse(target("")), want: store.InvalidContent},
		{name: "error - UserExpulse names a user who is no member", content: expulse(target(bob.user.GetId())), want: store.InvalidContent},
		{name: "error - a Statement with a target", content: &v1.Prop{TopicId: topicID, Type: v1.Prop_Statement, Target: target(bob.user.GetId())}, want: store.InvalidContent},
		{name: "error - a Statement with an empty target", content: &v1.Prop{TopicId: topicID, Type: v1.Prop_Statement, Target: target("")}, want: store.InvalidContent},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t)
			w.enroll(ada)
			w.enroll(bob)
			w.topic(ada, topicID)
			rec := ada.propOf(t, store.NewID(store.PropID), tt.content)
			switch tt.author {
			case "":
			case "-":
				rec.AuthorId = ""
			default:
				rec.AuthorId = tt.author
			}
			err := w.invoke(func(s store.Store) error { return s.CreateProp(ctx, ada.user.GetId(), rec) })
			assertKind(t, err, tt.want)
		})
	}
}

// What is not the ledger's to classify carries no Kind, so the layer above
// reads it as an internal failure, not a client error.
func TestLedger_BackendFailures(t *testing.T) {
	ada := newPerson(t, "ada")
	failing := func(*testing.T) ledger.KV { return failingKV{memkv.New().Begin()} }
	corrupt := func(objectType, attr string) func(*testing.T) ledger.KV {
		return func(t *testing.T) ledger.KV {
			w := newWorld(t)
			w.put(objectType, []byte("not json"), attr)
			return w.state.Begin()
		}
	}
	tests := []struct {
		name string
		kv   func(t *testing.T) ledger.KV
		call func(s store.Store) error
	}{
		{name: "error - GetUser over a failing KV", kv: failing, call: func(s store.Store) error { _, err := s.GetUser(ctx, "ada"); return err }},
		{name: "error - ListUsers over a failing KV", kv: failing, call: func(s store.Store) error { _, err := s.ListUsers(ctx); return err }},
		{name: "error - CreateUser over a failing KV", kv: failing, call: func(s store.Store) error { return s.(userCreator).CreateUser(ctx, ada.user, ada.PublicKey) }},
		{name: "error - GetUser over a stored record that is not the contract's JSON", kv: corrupt("user", "ada"), call: func(s store.Store) error { _, err := s.GetUser(ctx, "ada"); return err }},
		{name: "error - Credential over a stored email record that is not JSON", kv: corrupt("email", "ada@example.test"), call: func(s store.Store) error {
			_, _, err := s.(credentialer).Credential(ctx, "ada@example.test")
			return err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			kv := tt.kv(t)
			err := tt.call(ledger.New(kv, ledger.Local(kv), policy))
			if err == nil || store.KindOf(err) != "" {
				t.Fatalf("want an error without a Kind, got %v (Kind %q)", err, store.KindOf(err))
			}
		})
	}
}

func TestLedger_ListTopicVotes(t *testing.T) {
	w := newWorld(t)
	ada, bob := newPerson(t, "ada"), newPerson(t, "bob")
	topicID := store.NewID(store.TopicID)
	w.put("topic", canonical(t, ada.topic(t, topicID)), topicID)
	first := ada.vote(t, topicID, "p1", v1.Vote_For)
	last := ada.vote(t, topicID, "p3", v1.Vote_Abstain)
	middle := bob.vote(t, topicID, "p2", v1.Vote_Against)
	for _, v := range []*v1.VoteSigned{last, middle, first} {
		w.put("vote", canonical(t, v), topicID, v.GetContent().GetPropId(), v.GetContent().GetUserId())
	}

	tests := []struct {
		name   string
		userID string
		want   []*v1.VoteSigned
	}{
		{"success - a user's votes in key order", ada.user.GetId(), []*v1.VoteSigned{first, last}},
		{"success - every vote in key order when no user is named", "", []*v1.VoteSigned{first, middle, last}},
		{"success - a user with no votes", store.NewID(store.UserID), nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tx := w.state.Begin()
			got, err := ledger.New(tx, ledger.Local(tx), policy).ListTopicVotes(ctx, topicID, tt.userID)
			if err != nil || len(got) != len(tt.want) {
				t.Fatalf("got (%v, %v), want %d votes", got, err, len(tt.want))
			}
			for i := range got {
				assertRaw(t, canonical(t, got[i]), string(canonical(t, tt.want[i])))
			}
		})
	}

	t.Run("error - an unknown topic is NotFound", func(t *testing.T) {
		tx := w.state.Begin()
		_, err := ledger.New(tx, ledger.Local(tx), policy).ListTopicVotes(ctx, store.NewID(store.TopicID), "")
		assertKind(t, err, store.NotFound)
	})
}

// members is what store.Store will declare of membership.
type members interface {
	ListMembers(context.Context, string) ([]*v1.Member, error)
	GetMember(context.Context, string, string) (*v1.Member, error)
	ListMemberTopics(context.Context, string) ([]*v1.TopicSigned, error)
}

func (w *world) members() members {
	tx := w.state.Begin()
	return ledger.New(tx, ledger.Local(tx), policy)
}

func TestLedger_Members(t *testing.T) {
	w := newWorld(t)
	ada, bob := newPerson(t, "ada"), newPerson(t, "bob")
	w.enroll(ada)
	w.enroll(bob)
	adas, adas2, bobs := store.NewID(store.TopicID), store.NewID(store.TopicID), store.NewID(store.TopicID)
	adaTopic, adaTopic2 := w.topic(ada, adas), w.topic(ada, adas2)
	bobTopic := w.topic(bob, bobs)

	t.Run("success - a topic's author is its only member, joined when it was recorded", func(t *testing.T) {
		got, err := w.members().ListMembers(ctx, adas)
		want := &v1.Member{Id: ada.user.GetId(), Joined: adaTopic.GetRecorded()}
		if err != nil || len(got) != 1 || !proto.Equal(got[0], want) {
			t.Fatalf("got (%v, %v), want [%v]", got, err, want)
		}
	})
	t.Run("success - GetMember of the author", func(t *testing.T) {
		got, err := w.members().GetMember(ctx, bobs, bob.user.GetId())
		want := &v1.Member{Id: bob.user.GetId(), Joined: bobTopic.GetRecorded()}
		if err != nil || !proto.Equal(got, want) {
			t.Fatalf("got (%v, %v), want %v", got, err, want)
		}
	})
	t.Run("error - GetMember of a user who is not a member is NotFound", func(t *testing.T) {
		_, err := w.members().GetMember(ctx, adas, bob.user.GetId())
		assertKind(t, err, store.NotFound)
	})
	t.Run("error - an unknown topic is NotFound", func(t *testing.T) {
		unknown := store.NewID(store.TopicID)
		_, err := w.members().ListMembers(ctx, unknown)
		assertKind(t, err, store.NotFound)
		_, err = w.members().GetMember(ctx, unknown, ada.user.GetId())
		assertKind(t, err, store.NotFound)
	})
	t.Run("success - ListMemberTopics holds the topics a user is a member of, in key order", func(t *testing.T) {
		got, err := w.members().ListMemberTopics(ctx, ada.user.GetId())
		want := []*v1.TopicSigned{adaTopic, adaTopic2}
		if adas > adas2 {
			want = []*v1.TopicSigned{adaTopic2, adaTopic}
		}
		if err != nil || len(got) != 2 || !proto.Equal(got[0], want[0]) || !proto.Equal(got[1], want[1]) {
			t.Fatalf("got (%v, %v), want %v", got, err, want)
		}
	})
	t.Run("success - ListMemberTopics is empty for a user in no topic, or none named", func(t *testing.T) {
		for _, id := range []string{store.NewID(store.UserID), ""} {
			got, err := w.members().ListMemberTopics(ctx, id)
			if err != nil || len(got) != 0 {
				t.Errorf("ListMemberTopics(%q) = (%v, %v), want none", id, got, err)
			}
		}
	})
	t.Run("a topic signed by a key no user owns has no derivable member", func(t *testing.T) {
		orphans := newWorld(t)
		orphan := store.NewID(store.TopicID)
		orphans.put("topic", canonical(t, newPerson(t, "eve").topic(t, orphan)), orphan)
		_, err := orphans.members().ListMembers(ctx, orphan)
		if err == nil || store.KindOf(err) != "" {
			t.Errorf("ListMembers: want an error without a Kind, got %v", err)
		}
		_, err = orphans.members().GetMember(ctx, orphan, ada.user.GetId())
		if err == nil || store.KindOf(err) != "" {
			t.Errorf("GetMember: want an error without a Kind, got %v", err)
		}
		got, err := orphans.members().ListMemberTopics(ctx, ada.user.GetId())
		if err != nil || len(got) != 0 {
			t.Errorf("ListMemberTopics = (%v, %v), want the orphan skipped", got, err)
		}
	})
}

func assertRaw(t *testing.T, got []byte, want string) {
	t.Helper()
	if !bytes.Equal(got, []byte(want)) {
		t.Errorf("stored %s, want %s", got, want)
	}
}

func TestLedger_CreateProtocolRegistration(t *testing.T) {
	ada, bob := newPerson(t, "ada"), newPerson(t, "bob")
	topicID, protocolID := store.NewID(store.TopicID), store.NewID(store.ProtocolID)
	regID := store.NewID(store.ProtocolRegistrationID)
	reg := ada.registration(t, topicID, protocolID, regID)
	asAda := func(rec *v1.ProtocolRegistrationSigned) func(*world, registrar) error {
		return func(_ *world, s registrar) error { return s.CreateProtocolRegistration(ctx, ada.user.GetId(), rec) }
	}
	tests := []struct {
		name string
		call func(w *world, s registrar) error
		want store.Kind
		then func(t *testing.T, w *world)
	}{
		{
			name: "success - stored as canonical JSON under (topic, protocol, id), and its id held by its protocol",
			call: asAda(reg),
			then: func(t *testing.T, w *world) {
				assertRaw(t, w.raw("registration", topicID, protocolID, regID), string(canonical(t, reg)))
				assertRaw(t, w.raw("registrationof", regID), fmt.Sprintf(`{"id":%q}`, protocolID))
				assertRaw(t, w.raw("registrationsig", topicID, challengeOf(t, reg)), fmt.Sprintf(`{"id":%q}`, regID))
			},
		},
		{
			name: "error - a stored registration's content and signature under a new id is AlreadyExists",
			call: func(w *world, s registrar) error {
				w.must(func(st store.Store) error {
					return st.(registrar).CreateProtocolRegistration(ctx, ada.user.GetId(), reg)
				})
				return s.CreateProtocolRegistration(ctx, ada.user.GetId(), replay(reg, store.NewID(store.ProtocolRegistrationID)))
			},
			want: store.AlreadyExists,
		},
		{
			name: "error - a stored registration's signature re-encoded with its other s, under a new id, is AlreadyExists",
			call: func(w *world, s registrar) error {
				w.must(func(st store.Store) error {
					return st.(registrar).CreateProtocolRegistration(ctx, ada.user.GetId(), reg)
				})
				rec := replay(reg, store.NewID(store.ProtocolRegistrationID))
				rec.UserSignature.Assertion.Signature = otherS(t, rec.GetUserSignature().GetAssertion().GetSignature())
				return s.CreateProtocolRegistration(ctx, ada.user.GetId(), rec)
			},
			want: store.AlreadyExists,
		},
		{
			name: "error - the same id twice is AlreadyExists",
			call: func(w *world, s registrar) error {
				w.must(func(st store.Store) error {
					return st.(registrar).CreateProtocolRegistration(ctx, ada.user.GetId(), reg)
				})
				return s.CreateProtocolRegistration(ctx, ada.user.GetId(), reg)
			},
			want: store.AlreadyExists,
		},
		{
			name: "error - the same id under another protocol of the topic is AlreadyExists",
			call: func(w *world, s registrar) error {
				w.must(func(st store.Store) error {
					return st.(registrar).CreateProtocolRegistration(ctx, ada.user.GetId(), reg)
				})
				return s.CreateProtocolRegistration(ctx, ada.user.GetId(), ada.registration(t, topicID, store.NewID(store.ProtocolID), regID))
			},
			want: store.AlreadyExists,
		},
		{name: "error - a digest that is unset", call: asAda(withDigest(t, ada, topicID, protocolID, regID, "")), want: store.InvalidContent},
		{name: "error - a digest without its prefix", call: asAda(withDigest(t, ada, topicID, protocolID, regID, strings.Repeat("ab", 32))), want: store.InvalidContent},
		{name: "error - a digest of the wrong length", call: asAda(withDigest(t, ada, topicID, protocolID, regID, "sha256:"+strings.Repeat("ab", 31))), want: store.InvalidContent},
		{name: "error - a digest in upper case", call: asAda(withDigest(t, ada, topicID, protocolID, regID, "sha256:"+strings.Repeat("AB", 32))), want: store.InvalidContent},
		{
			name: "error - a caller who is not the signer is Unauthenticated whatever the id",
			call: func(_ *world, s registrar) error {
				return s.CreateProtocolRegistration(ctx, store.NewID(store.UserID), ada.registration(t, topicID, protocolID, "not-an-id"))
			},
			want: store.Unauthenticated,
		},
		{
			name: "error - a tampered signature is SignatureInvalid",
			call: func(_ *world, s registrar) error {
				rec := ada.registration(t, topicID, protocolID, regID)
				rec.Content.ProtocolSha256 = "sha256:" + strings.Repeat("cd", 32)
				return s.CreateProtocolRegistration(ctx, ada.user.GetId(), rec)
			},
			want: store.SignatureInvalid,
		},
		{
			name: "error - a tampered signature outside the window is SignatureInvalid",
			call: func(_ *world, s registrar) error {
				rec := signedFrom(ada.registration(t, topicID, protocolID, regID), -time.Hour)
				rec.Content.ProtocolSha256 = "sha256:" + strings.Repeat("cd", 32)
				return s.CreateProtocolRegistration(ctx, ada.user.GetId(), rec)
			},
			want: store.SignatureInvalid,
		},
		{name: "success - signed the window before recorded", call: asAda(signedFrom(ada.registration(t, topicID, protocolID, regID), -store.SignatureWindow))},
		{name: "success - signed the window after recorded", call: asAda(signedFrom(ada.registration(t, topicID, protocolID, regID), store.SignatureWindow))},
		{name: "error - signed a millisecond more than the window before recorded", call: asAda(signedFrom(ada.registration(t, topicID, protocolID, regID), -store.SignatureWindow-time.Millisecond)), want: store.SignatureStale},
		{name: "error - signed a millisecond more than the window after recorded", call: asAda(signedFrom(ada.registration(t, topicID, protocolID, regID), store.SignatureWindow+time.Millisecond)), want: store.SignatureStale},
		{name: "error - a stale signature over an unset digest is SignatureStale", call: asAda(signedFrom(withDigest(t, ada, topicID, protocolID, regID, ""), time.Hour)), want: store.SignatureStale},
		{name: "error - id that is not a registration id", call: asAda(ada.registration(t, topicID, protocolID, store.NewID(store.PropID))), want: store.InvalidContent},
		{name: "error - id the world state cannot hold", call: asAda(ada.registration(t, topicID, protocolID, unholdable)), want: store.InvalidContent},
		{name: "error - topic id that is not a topic id", call: asAda(ada.registration(t, "t", protocolID, regID)), want: store.InvalidContent},
		{name: "error - topic id the world state cannot hold", call: asAda(ada.registration(t, unholdable, protocolID, regID)), want: store.InvalidContent},
		{name: "error - protocol id that is not a protocol id", call: asAda(ada.registration(t, topicID, store.NewID(store.TopicID), regID)), want: store.InvalidContent},
		{name: "error - protocol id unset", call: asAda(ada.registration(t, topicID, "", regID)), want: store.InvalidContent},
		{name: "error - a topic that does not exist", call: asAda(ada.registration(t, store.NewID(store.TopicID), protocolID, regID)), want: store.InvalidContent},
		{
			name: "error - author_id that is not the caller",
			call: func(_ *world, s registrar) error {
				rec := ada.registration(t, topicID, protocolID, regID)
				rec.AuthorId = bob.user.GetId()
				return s.CreateProtocolRegistration(ctx, ada.user.GetId(), rec)
			},
			want: store.InvalidContent,
		},
		{
			name: "error - author_id unset",
			call: func(_ *world, s registrar) error {
				rec := ada.registration(t, topicID, protocolID, regID)
				rec.AuthorId = ""
				return s.CreateProtocolRegistration(ctx, ada.user.GetId(), rec)
			},
			want: store.InvalidContent,
		},
		{
			name: "error - a caller who is not a member of the topic",
			call: func(_ *world, s registrar) error {
				return s.CreateProtocolRegistration(ctx, bob.user.GetId(), bob.registration(t, topicID, protocolID, regID))
			},
			want: store.InvalidContent,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t)
			w.enroll(ada)
			w.enroll(bob)
			w.topic(ada, topicID)
			err := w.invoke(func(s store.Store) error { return tt.call(w, s.(registrar)) })
			assertKind(t, err, tt.want)
			if tt.then != nil {
				tt.then(t, w)
			}
			if tt.want != "" && tt.want != store.AlreadyExists && w.raw("registration", topicID, protocolID, regID) != nil {
				t.Error("a refused registration was stored")
			}
		})
	}
}

func TestLedger_ListProtocolRegistrations(t *testing.T) {
	ada := newPerson(t, "ada")
	topicID, otherTopicID := store.NewID(store.TopicID), store.NewID(store.TopicID)
	protocolID, otherProtocolID := store.NewID(store.ProtocolID), store.NewID(store.ProtocolID)
	// Minted oldest first, written newest first.
	first, second, third := store.NewID(store.ProtocolRegistrationID), store.NewID(store.ProtocolRegistrationID), store.NewID(store.ProtocolRegistrationID)
	w := newWorld(t)
	w.enroll(ada)
	w.topic(ada, topicID)
	w.topic(ada, otherTopicID)
	draft := func(pair string) string { return "sha256:" + strings.Repeat(pair, 32) }
	for _, rec := range []*v1.ProtocolRegistrationSigned{
		withDigest(t, ada, topicID, protocolID, third, draft("03")),
		withDigest(t, ada, topicID, protocolID, first, draft("01")),
		withDigest(t, ada, topicID, protocolID, second, draft("02")),
		ada.registration(t, topicID, otherProtocolID, store.NewID(store.ProtocolRegistrationID)),
		ada.registration(t, otherTopicID, protocolID, store.NewID(store.ProtocolRegistrationID)),
	} {
		w.must(func(s store.Store) error { return s.(registrar).CreateProtocolRegistration(ctx, ada.user.GetId(), rec) })
	}
	// A protocol whose id begins with another's: its prefix must not reach it.
	w.put("registration", canonical(t, ada.registration(t, topicID, protocolID+"x", "preg:x")), topicID, protocolID+"x", "preg:x")

	tests := []struct {
		name              string
		topicID, protocol string
		want              []string
		wantKind          store.Kind
	}{
		{name: "success - oldest first, and only this protocol's", topicID: topicID, protocol: protocolID, want: []string{first, second, third}},
		{name: "success - none for a protocol with none", topicID: topicID, protocol: store.NewID(store.ProtocolID)},
		{name: "success - none for a topic with none", topicID: store.NewID(store.TopicID), protocol: protocolID},
		{name: "error - topic the world state cannot hold", topicID: unholdable, protocol: protocolID, wantKind: store.InvalidContent},
		{name: "error - protocol the world state cannot hold", topicID: topicID, protocol: unholdable, wantKind: store.InvalidContent},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []*v1.ProtocolRegistrationSigned
			err := w.invoke(func(s store.Store) (err error) {
				got, err = s.(registrar).ListProtocolRegistrations(ctx, tt.topicID, tt.protocol)
				return err
			})
			assertKind(t, err, tt.wantKind)
			var ids []string
			for _, r := range got {
				ids = append(ids, r.GetId())
			}
			if !slices.Equal(ids, tt.want) {
				t.Errorf("ids = %v, want %v", ids, tt.want)
			}
		})
	}
}

func withDigest(t *testing.T, p *person, topicID, protocolID, id, digest string) *v1.ProtocolRegistrationSigned {
	t.Helper()
	content := &v1.ProtocolRegistration{TopicId: topicID, ProtocolId: protocolID, ProtocolSha256: digest}
	interp, sig := p.sign(t, content)
	return &v1.ProtocolRegistrationSigned{Id: id, Recorded: at, AuthorId: p.user.GetId(), Content: content, Interpretation: interp, UserSignature: sig}
}

// signedFrom moves rec's recorded so its signature lies d from it: before it
// when d is negative. recorded is not in the challenge, so the signature stands.
func signedFrom(rec *v1.ProtocolRegistrationSigned, d time.Duration) *v1.ProtocolRegistrationSigned {
	rec.Recorded = timestamppb.New(rec.GetUserSignature().GetTime().AsTime().Add(-d))
	return rec
}

// replay is rec's content and signature under id.
func replay(rec *v1.ProtocolRegistrationSigned, id string) *v1.ProtocolRegistrationSigned {
	again := proto.Clone(rec).(*v1.ProtocolRegistrationSigned)
	again.Id = id
	return again
}

// challengeOf is the hex of what rec's signature covers.
func challengeOf(t *testing.T, rec *v1.ProtocolRegistrationSigned) string {
	t.Helper()
	sig := rec.GetUserSignature()
	c, err := signing.UserChallenge(rec.GetContent(), rec.GetInterpretation(), sig.GetKeyId(), sig.GetTime())
	if err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(c)
}

// otherS is an ES256 signature, base64url of ASN.1 DER, with s replaced by
// n-s: different bytes that verify over the same digest.
func otherS(t *testing.T, sig string) string {
	t.Helper()
	der, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil {
		t.Fatal(err)
	}
	var rs struct{ R, S *big.Int }
	if _, err := asn1.Unmarshal(der, &rs); err != nil {
		t.Fatal(err)
	}
	rs.S = new(big.Int).Sub(elliptic.P256().Params().N, rs.S)
	der, err = asn1.Marshal(rs)
	if err != nil {
		t.Fatal(err)
	}
	return base64.RawURLEncoding.EncodeToString(der)
}
