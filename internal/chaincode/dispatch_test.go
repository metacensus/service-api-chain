package chaincode_test

import (
	"strings"
	"testing"

	"github.com/metacensus/library-api/go/signing"
	"github.com/metacensus/library-api/go/store"
	"github.com/metacensus/library-api/go/store/storetest"

	"github.com/metacensus/service-api-chain/internal/chaincode"
	"github.com/metacensus/service-api-chain/internal/fabrictest"
	"github.com/metacensus/service-api-chain/internal/ledger"
	"github.com/metacensus/service-api-chain/internal/ledger/memkv"
	"github.com/metacensus/service-api-chain/internal/wire"
)

var policy = signing.ParticipantPolicy(storetest.Origin)

func dispatch(fn string, args [][]byte) (out []byte, err error) {
	err = memkv.New().Invoke(func(tx *memkv.Tx) (err error) {
		out, err = chaincode.Dispatch(tx, ledger.Local(tx), policy, fn, args)
		return err
	})
	return out, err
}

func TestDispatchRejects(t *testing.T) {
	tests := []struct {
		name string
		fn   string
		args [][]byte
	}{
		{name: "unknown transaction", fn: "DeleteEverything"},
		{name: "empty transaction name", fn: ""},
		{name: "GetUser without its id", fn: wire.GetUser},
		{name: "GetUser with an extra argument", fn: wire.GetUser, args: wire.EncodeStrings("a", "b")},
		{name: "GetProp with one argument", fn: wire.GetProp, args: wire.EncodeStrings("t")},
		{name: "ListUsers with an argument", fn: wire.ListUsers, args: wire.EncodeStrings("x")},
		{name: "ListTopicVotes without the user", fn: wire.ListTopicVotes, args: wire.EncodeStrings("t")},
		{name: "ListMembers without the topic", fn: wire.ListMembers},
		{name: "GetMember without the user", fn: wire.GetMember, args: wire.EncodeStrings("t")},
		{name: "ListMemberTopics without the user", fn: wire.ListMemberTopics},
		{name: "Authenticate with one argument", fn: wire.Authenticate, args: wire.EncodeStrings("a")},
		{name: "Authenticate with an undecodable assertion", fn: wire.Authenticate, args: [][]byte{nil, []byte("c"), {0xff, 0xff}}},
		{name: "Authenticate with undecodable key ids", fn: wire.Authenticate, args: [][]byte{{0xff}, []byte("c"), nil}},
		{name: "CreateAccount with one argument", fn: wire.CreateAccount, args: wire.EncodeStrings("a")},
		{name: "CreateAccount with an undecodable record", fn: wire.CreateAccount, args: [][]byte{{0xff, 0xff}, []byte("k"), []byte("c"), []byte("h")}},
		{name: "EnrollKey with two arguments", fn: wire.EnrollKey, args: wire.EncodeStrings("u", "r")},
		{name: "EnrollKey with an undecodable record", fn: wire.EnrollKey, args: [][]byte{[]byte("u"), {0xff, 0xff}, nil}},
		{name: "EnrollKey with an undecodable possession", fn: wire.EnrollKey, args: [][]byte{[]byte("u"), nil, {0xff, 0xff}}},
		{name: "ListKeys without the user", fn: wire.ListKeys},
		{name: "CreateTopic with an undecodable record", fn: wire.CreateTopic, args: [][]byte{[]byte("u"), {0xff, 0xff}}},
		{name: "ListProtocolRegistrations without the protocol", fn: wire.ListProtocolRegistrations, args: wire.EncodeStrings("t")},
		{name: "CreateProtocolRegistration with an undecodable record", fn: wire.CreateProtocolRegistration, args: [][]byte{[]byte("u"), {0xff, 0xff}}},
		{name: "SetVote with one argument", fn: wire.SetVote, args: wire.EncodeStrings("u")},
		{name: "AuthorizeWrite without the digest", fn: wire.AuthorizeWrite, args: wire.EncodeStrings("u", "k")},
		{name: "GetAuthorization without its digest", fn: wire.GetAuthorization},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, err := dispatch(tt.fn, tt.args)
			if got := store.KindOf(err); got != store.InvalidContent {
				t.Fatalf("Kind = %q (err %v), want %q", got, err, store.InvalidContent)
			}
			if out != nil {
				t.Errorf("a refused transaction answered %q", out)
			}
		})
	}
}

func TestDispatchGetKey(t *testing.T) {
	state := memkv.New()
	run := func(fn string, args [][]byte) (out []byte, err error) {
		err = state.Invoke(func(tx *memkv.Tx) (err error) {
			out, err = chaincode.Dispatch(tx, ledger.Local(tx), policy, fn, args)
			return err
		})
		return out, err
	}
	ada := fabrictest.NewPerson(t)
	user := ada.User(t, storetest.Origin, store.NewID(store.UserID), "ada@example.test")
	enroll, err := wire.EncodeCreateAccount(user, ada.PublicKey, "c", "h")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := run(wire.CreateAccount, enroll); err != nil {
		t.Fatalf("enroll: %v", err)
	}

	t.Run("success - an enrolled key", func(t *testing.T) {
		out, err := run(wire.GetKey, wire.EncodeStrings(ada.KeyID))
		if err != nil {
			t.Fatal(err)
		}
		items, err := wire.DecodeList(out)
		if err != nil || len(items) != 3 || string(items[0]) != user.GetId() || string(items[1]) != ada.PublicKey || len(items[2]) != 0 {
			t.Fatalf("got (%q, %v), want [%s %s \"\"]", items, err, user.GetId(), ada.PublicKey)
		}
	})
	t.Run("error - an unknown key is NotFound", func(t *testing.T) {
		_, err := run(wire.GetKey, wire.EncodeStrings("nobody"))
		if store.KindOf(err) != store.NotFound {
			t.Fatalf("Kind = %q (err %v), want NotFound", store.KindOf(err), err)
		}
	})
	t.Run("error - without its key id", func(t *testing.T) {
		_, err := run(wire.GetKey, nil)
		if store.KindOf(err) != store.InvalidContent {
			t.Fatalf("Kind = %q (err %v), want InvalidContent", store.KindOf(err), err)
		}
	})
}

func TestDispatchGetAuthorization(t *testing.T) {
	state := memkv.New()
	run := func(fn string, args [][]byte) (out []byte, err error) {
		err = state.Invoke(func(tx *memkv.Tx) (err error) {
			out, err = chaincode.Dispatch(tx, ledger.Local(tx), policy, fn, args)
			return err
		})
		return out, err
	}
	ada := fabrictest.NewPerson(t)
	user := ada.User(t, storetest.Origin, store.NewID(store.UserID), "ada@example.test")
	enroll, err := wire.EncodeCreateAccount(user, ada.PublicKey, "c", "h")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := run(wire.CreateAccount, enroll); err != nil {
		t.Fatalf("enroll: %v", err)
	}
	digest, err := ledger.Digest(user)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := run(wire.AuthorizeWrite, wire.EncodeStrings(user.GetId(), ada.KeyID, digest)); err != nil {
		t.Fatalf("AuthorizeWrite: %v", err)
	}

	t.Run("success - an authorized digest answers its key id", func(t *testing.T) {
		out, err := run(wire.GetAuthorization, wire.EncodeStrings(digest))
		if err != nil || string(out) != ada.KeyID {
			t.Fatalf("got (%q, %v), want %q", out, err, ada.KeyID)
		}
	})
	t.Run("error - a digest no key authorized is NotFound", func(t *testing.T) {
		_, err := run(wire.GetAuthorization, wire.EncodeStrings(strings.Repeat("0", 64)))
		if store.KindOf(err) != store.NotFound {
			t.Fatalf("Kind = %q (err %v), want NotFound", store.KindOf(err), err)
		}
	})
}
