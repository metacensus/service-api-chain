package gateway

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/hyperledger/fabric-gateway/pkg/client"
	"github.com/hyperledger/fabric-protos-go-apiv2/peer"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/metacensus/library-api/go/metacensus/v1"
	"github.com/metacensus/library-api/go/store"
	"github.com/metacensus/library-api/go/store/storetest"

	"github.com/metacensus/service-api-chain/internal/channels"
	"github.com/metacensus/service-api-chain/internal/fabrictest"
	"github.com/metacensus/service-api-chain/internal/ledger"
	"github.com/metacensus/service-api-chain/internal/wire"
)

const (
	topicID      = "topc:0192a642-817d-7a3e-a282-d7a282ebd482"
	topicChannel = "metacensus.topic.0192a642-817d-7a3e-a282-d7a282ebd482"
	propID       = "prop:0192a642-817d-7a3e-a282-d7a282ebd483"
	protocolID   = "prtc:0192a642-817d-7a3e-a282-d7a282ebd485"
)

var (
	errBoom = errors.New("boom")

	user         = &v1.UserSigned{Id: "u1"}
	key          = &v1.KeySigned{Id: "k1", Content: &v1.Key{UserId: "u1"}}
	possession   = &v1.Signature{KeyId: "kid"}
	revocation   = &v1.KeyRevocationSigned{Id: "key-revocation:0192a642-817d-7a3e-a282-d7a282ebd486", Content: &v1.KeyRevocation{KeyIds: []string{"kid"}, UserId: "u1"}}
	topic        = &v1.TopicSigned{Id: topicID}
	prop         = &v1.PropSigned{Id: propID, Content: &v1.Prop{TopicId: topicID}}
	registration = &v1.ProtocolRegistrationSigned{Id: "preg:0192a642-817d-7a3e-a282-d7a282ebd484", Content: &v1.ProtocolRegistration{TopicId: topicID, ProtocolId: protocolID}}
	vote         = &v1.VoteSigned{Content: &v1.Vote{TopicId: topicID, PropId: propID, UserId: "u1"}}
)

func mustRecord(t *testing.T, m proto.Message) []byte {
	t.Helper()
	b, err := wire.Record(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func mustList[R proto.Message](t *testing.T, recs []R) []byte {
	t.Helper()
	b, err := wire.EncodeRecords(recs)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func assertCall(t *testing.T, f *fakeContract, submit bool, name string, wantArgs [][]byte) {
	t.Helper()
	if len(f.calls) != 1 {
		t.Fatalf("%d invocations, want 1", len(f.calls))
	}
	assertInvocation(t, f.calls[0], submit, name, wantArgs)
}

func assertInvocation(t *testing.T, c call, submit bool, name string, wantArgs [][]byte) {
	t.Helper()
	if c.submit != submit || c.name != name {
		t.Errorf("invoked %q (submit=%v), want %q (submit=%v)", c.name, c.submit, name, submit)
	}
	if !slices.EqualFunc(c.args, wantArgs, bytes.Equal) {
		t.Errorf("args = %q, want %q", c.args, wantArgs)
	}
}

func mustDigest(t *testing.T, m proto.Message) string {
	t.Helper()
	d, err := ledger.Digest(m)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func assertKind(t *testing.T, err error, want store.Kind) {
	t.Helper()
	if got := store.KindOf(err); got != want {
		t.Errorf("kind = %q, want %q (err: %v)", got, want, err)
	}
}

func TestStore_Writes(t *testing.T) {
	tests := []struct {
		name   string
		method string
		call   func(s store.Store) error
		// authorizes is a signed write on a channel other than
		// metacensus.users, which submits its record's authorization first.
		authorizes proto.Message
		wantArgs   func(t *testing.T) [][]byte
	}{
		{
			name:   "success - CreateAccount",
			method: wire.CreateAccount,
			call:   func(s store.Store) error { return createAccount(t.Context(), s, user, "pub") },
			wantArgs: func(t *testing.T) [][]byte {
				return [][]byte{mustRecord(t, user), []byte("pub"), []byte("Y3JlZGVudGlhbA"), []byte("aGFuZGxl")}
			},
		},
		{
			name:   "success - EnrollKey",
			method: wire.EnrollKey,
			call:   func(s store.Store) error { return s.EnrollKey(t.Context(), "u1", key, possession) },
			wantArgs: func(t *testing.T) [][]byte {
				return [][]byte{[]byte("u1"), mustRecord(t, key), mustRecord(t, possession)}
			},
		},
		{
			name:   "success - CreateKeyRevocation",
			method: wire.CreateKeyRevocation,
			call: func(s store.Store) error {
				return s.(*chainStore).CreateKeyRevocation(t.Context(), "u1", revocation)
			},
			wantArgs: func(t *testing.T) [][]byte {
				return [][]byte{[]byte("u1"), mustRecord(t, revocation)}
			},
		},
		{
			name:       "success - CreateTopic",
			method:     wire.CreateTopic,
			authorizes: topic,
			call:       func(s store.Store) error { return s.CreateTopic(t.Context(), "u1", topic) },
			wantArgs: func(t *testing.T) [][]byte {
				return [][]byte{[]byte("u1"), mustRecord(t, topic)}
			},
		},
		{
			name:       "success - CreateProp",
			method:     wire.CreateProp,
			authorizes: prop,
			call:       func(s store.Store) error { return s.CreateProp(t.Context(), "u1", prop) },
			wantArgs: func(t *testing.T) [][]byte {
				return [][]byte{[]byte("u1"), mustRecord(t, prop)}
			},
		},
		{
			name:       "success - CreateProtocolRegistration",
			method:     wire.CreateProtocolRegistration,
			authorizes: registration,
			call: func(s store.Store) error {
				return s.(*chainStore).CreateProtocolRegistration(t.Context(), "u1", registration)
			},
			wantArgs: func(t *testing.T) [][]byte {
				return [][]byte{[]byte("u1"), mustRecord(t, registration)}
			},
		},
		{
			name:       "success - SetVote",
			method:     wire.SetVote,
			authorizes: vote,
			call:       func(s store.Store) error { return s.SetVote(t.Context(), "u1", vote) },
			wantArgs: func(t *testing.T) [][]byte {
				return [][]byte{[]byte("u1"), mustRecord(t, vote)}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeContract{}
			if err := tt.call(storeOver(f)); err != nil {
				t.Fatalf("err = %v", err)
			}
			if tt.authorizes != nil {
				if len(f.calls) != 2 {
					t.Fatalf("%d invocations, want the authorization and the write", len(f.calls))
				}
				assertInvocation(t, f.calls[0], true, wire.AuthorizeWrite, wire.EncodeStrings("u1", "", mustDigest(t, tt.authorizes)))
				f.calls = f.calls[1:]
			}
			assertCall(t, f, true, tt.method, tt.wantArgs(t))
		})

		t.Run("error - "+tt.method+" classified from the chaincode", func(t *testing.T) {
			f := &fakeContract{err: statusWithDetails(t, codes.Aborted, wire.ErrorMessage(store.AlreadyExists))}
			err := tt.call(storeOver(f))
			assertKind(t, err, store.AlreadyExists)
		})

		t.Run("error - "+tt.method+" unclassified", func(t *testing.T) {
			f := &fakeContract{err: errBoom}
			err := tt.call(storeOver(f))
			assertKind(t, err, "")
			if !errors.Is(err, errBoom) {
				t.Errorf("cause lost: %v", err)
			}
		})
	}
}

// A signed write on another channel stops at a refused authorization, before
// anything is provisioned or written. A read conflict on the authorization is
// its key's revocation, so Unauthenticated.
func TestStore_Authorization(t *testing.T) {
	conflict := func(code peer.TxValidationCode) error { return &client.CommitError{TransactionID: "tx", Code: code} }
	refusals := []struct {
		name string
		err  error
		want store.Kind
	}{
		{name: "a read conflict is Unauthenticated", err: conflict(peer.TxValidationCode_MVCC_READ_CONFLICT), want: store.Unauthenticated},
		{name: "a phantom read conflict stays Unavailable", err: conflict(peer.TxValidationCode_PHANTOM_READ_CONFLICT), want: store.Unavailable},
		{name: "the chaincode's refusal keeps its Kind", err: statusWithDetails(t, codes.Aborted, wire.ErrorMessage(store.Unauthenticated)), want: store.Unauthenticated},
	}
	writes := []struct {
		name string
		call func(s store.Store) error
	}{
		{name: wire.CreateTopic, call: func(s store.Store) error { return s.CreateTopic(t.Context(), "u1", topic) }},
		{name: wire.CreateProp, call: func(s store.Store) error { return s.CreateProp(t.Context(), "u1", prop) }},
		{name: wire.CreateProtocolRegistration, call: func(s store.Store) error { return s.CreateProtocolRegistration(t.Context(), "u1", registration) }},
		{name: wire.SetVote, call: func(s store.Store) error { return s.SetVote(t.Context(), "u1", vote) }},
	}
	for _, r := range refusals {
		for _, w := range writes {
			t.Run("error - "+w.name+": "+r.name, func(t *testing.T) {
				n := &fakeNetwork{contracts: map[string]*fakeContract{channels.Users: {err: r.err}}}
				provisioned := false
				err := w.call(newStore(n.contract, func(context.Context, string) error { provisioned = true; return nil }))
				assertKind(t, err, r.want)
				if len(n.asked) != 1 || provisioned {
					t.Errorf("after a refused authorization: invoked on %q, provisioned %v", n.asked, provisioned)
				}
			})
		}
	}
}

func TestStore_Authenticate(t *testing.T) {
	assertion := &v1.Signature_Assertion{Signature: "sig"}
	tests := []struct {
		name     string
		out      []byte
		err      error
		wantID   string
		wantKind store.Kind
		wantErr  bool
	}{
		{name: "success - the owner", out: []byte("u1"), wantID: "u1"},
		{name: "error - unauthenticated from the chaincode", err: statusWithDetails(t, codes.Aborted, wire.ErrorMessage(store.Unauthenticated)), wantKind: store.Unauthenticated, wantErr: true},
		{name: "error - unclassified", err: errBoom, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeContract{out: tt.out, err: tt.err}
			id, err := storeOver(f).(*chainStore).Authenticate(t.Context(), []string{"k1", "k2"}, []byte("c"), assertion)
			assertCall(t, f, false, wire.Authenticate, [][]byte{wire.EncodeList(wire.EncodeStrings("k1", "k2")), []byte("c"), mustRecord(t, assertion)})
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			assertKind(t, err, tt.wantKind)
			if id != tt.wantID {
				t.Errorf("got %q, want %q", id, tt.wantID)
			}
		})
	}
}

type getCase[R proto.Message] struct {
	name   string
	method string
	call   func(s store.Store) (R, error)
	args   []string
	want   R
}

func runGet[R proto.Message](t *testing.T, tt getCase[R]) {
	t.Run("success - "+tt.name, func(t *testing.T) {
		f := &fakeContract{out: mustRecord(t, tt.want)}
		got, err := tt.call(storeOver(f))
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		assertCall(t, f, false, tt.method, wire.EncodeStrings(tt.args...))
		if !proto.Equal(got, tt.want) {
			t.Errorf("got %v, want %v", got, tt.want)
		}
	})
	t.Run("error - "+tt.name+" not found", func(t *testing.T) {
		f := &fakeContract{err: statusWithDetails(t, codes.Aborted, wire.ErrorMessage(store.NotFound))}
		_, err := tt.call(storeOver(f))
		assertKind(t, err, store.NotFound)
	})
	t.Run("error - "+tt.name+" undecodable result", func(t *testing.T) {
		f := &fakeContract{out: []byte{0xff, 0xff}}
		_, err := tt.call(storeOver(f))
		if err == nil {
			t.Fatal("err = nil")
		}
		assertKind(t, err, "")
	})
}

func TestStore_Get(t *testing.T) {
	runGet(t, getCase[*v1.UserSigned]{name: "GetUser", method: wire.GetUser, args: []string{"u1"}, want: user,
		call: func(s store.Store) (*v1.UserSigned, error) { return s.GetUser(t.Context(), "u1") }})
	runGet(t, getCase[*v1.TopicSigned]{name: "GetTopic", method: wire.GetTopic, args: []string{topicID}, want: topic,
		call: func(s store.Store) (*v1.TopicSigned, error) { return s.GetTopic(t.Context(), topicID) }})
	runGet(t, getCase[*v1.PropSigned]{name: "GetProp", method: wire.GetProp, args: []string{topicID, propID}, want: prop,
		call: func(s store.Store) (*v1.PropSigned, error) { return s.GetProp(t.Context(), topicID, propID) }})
}

type listCase[R proto.Message] struct {
	name   string
	method string
	call   func(s store.Store) ([]R, error)
	args   []string
	want   []R
}

func runList[R proto.Message](t *testing.T, tt listCase[R]) {
	t.Run("success - "+tt.name, func(t *testing.T) {
		f := &fakeContract{out: mustList(t, tt.want)}
		got, err := tt.call(storeOver(f))
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		assertCall(t, f, false, tt.method, wire.EncodeStrings(tt.args...))
		if !slices.EqualFunc(got, tt.want, func(a, b R) bool { return proto.Equal(a, b) }) {
			t.Errorf("got %v, want %v", got, tt.want)
		}
	})
	t.Run("success - "+tt.name+" empty", func(t *testing.T) {
		got, err := tt.call(storeOver(&fakeContract{}))
		if err != nil || len(got) != 0 {
			t.Errorf("got (%v, %v), want empty", got, err)
		}
	})
	t.Run("error - "+tt.name+" unavailable", func(t *testing.T) {
		_, err := tt.call(storeOver(&fakeContract{err: context.Canceled}))
		assertKind(t, err, store.Unavailable)
	})
	t.Run("error - "+tt.name+" malformed list", func(t *testing.T) {
		_, err := tt.call(storeOver(&fakeContract{out: []byte{0xff}}))
		if err == nil {
			t.Fatal("err = nil")
		}
		assertKind(t, err, "")
	})
}

func TestStore_List(t *testing.T) {
	runList(t, listCase[*v1.UserSigned]{name: "ListUsers", method: wire.ListUsers, want: []*v1.UserSigned{user, {Id: "u2"}},
		call: func(s store.Store) ([]*v1.UserSigned, error) { return s.ListUsers(t.Context()) }})
	runList(t, listCase[*v1.KeyRevocationSigned]{name: "ListKeyRevocations", method: wire.ListKeyRevocations, args: []string{"u1"}, want: []*v1.KeyRevocationSigned{revocation},
		call: func(s store.Store) ([]*v1.KeyRevocationSigned, error) {
			return s.(*chainStore).ListKeyRevocations(t.Context(), "u1")
		}})
	runList(t, listCase[*v1.TopicSigned]{name: "ListTopics", method: wire.ListTopics, want: []*v1.TopicSigned{topic},
		call: func(s store.Store) ([]*v1.TopicSigned, error) { return s.ListTopics(t.Context()) }})
	runList(t, listCase[*v1.PropSigned]{name: "ListProps", method: wire.ListProps, args: []string{topicID}, want: []*v1.PropSigned{prop},
		call: func(s store.Store) ([]*v1.PropSigned, error) { return s.ListProps(t.Context(), topicID) }})
	runList(t, listCase[*v1.ProtocolRegistrationSigned]{name: "ListProtocolRegistrations", method: wire.ListProtocolRegistrations, args: []string{topicID, protocolID}, want: []*v1.ProtocolRegistrationSigned{registration},
		call: func(s store.Store) ([]*v1.ProtocolRegistrationSigned, error) {
			return s.(*chainStore).ListProtocolRegistrations(t.Context(), topicID, protocolID)
		}})
	runList(t, listCase[*v1.VoteSigned]{name: "ListVotes", method: wire.ListVotes, args: []string{topicID, propID}, want: []*v1.VoteSigned{vote},
		call: func(s store.Store) ([]*v1.VoteSigned, error) { return s.ListVotes(t.Context(), topicID, propID) }})
}

// The unsigned papers cross the gateway's real encoding into the chaincode's
// real dispatch, over a memkv per channel, and a screening prop naming one is
// accepted on its topic's channel.
func TestNetwork_Papers(t *testing.T) {
	n := newNetwork()
	s := n.unsigned()
	cs := s.chainStore
	ctx := t.Context()
	p := fabrictest.NewPerson(t)
	u := p.User(t, storetest.Origin, store.NewID(store.UserID), "ada@example.test")
	if err := createAccount(ctx, cs, u, p.PublicKey); err != nil {
		t.Fatal(err)
	}
	ada := member{Person: p, id: u.GetId()}
	topic := ada.topic(t, time.Unix(1_700_000_000, 0).UTC())
	if err := cs.CreateTopic(ctx, ada.id, topic); err != nil {
		t.Fatal(err)
	}
	pub := &v1.Publication{Id: store.NewID(store.PublicationID), Identifiers: []*v1.Identifier{{Scheme: v1.Identifier_Doi, Value: "10.1/p"}}}
	if err := cs.CreatePublication(ctx, pub); err != nil {
		t.Fatal(err)
	}
	paper := &v1.Paper{Id: store.NewID(store.PaperID), TopicId: topic.GetId(), PublicationId: pub.GetId(), Recorded: timestamppb.Now(), AuthorId: ada.id}
	if err := s.CreatePaper(ctx, paper); err != nil {
		t.Fatalf("CreatePaper: %v", err)
	}

	t.Run("success - the paper reads back by id, by publication and in its topic's list", func(t *testing.T) {
		got, err := s.GetPaper(ctx, topic.GetId(), paper.GetId())
		if err != nil || !proto.Equal(got, paper) {
			t.Errorf("GetPaper = (%v, %v), want %v", got, err, paper)
		}
		found, err := s.FindPaper(ctx, topic.GetId(), pub.GetId())
		if err != nil || !proto.Equal(found, paper) {
			t.Errorf("FindPaper = (%v, %v), want %v", found, err, paper)
		}
		all, err := s.ListPapers(ctx, topic.GetId())
		if err != nil || len(all) != 1 || !proto.Equal(all[0], paper) {
			t.Errorf("ListPapers = (%v, %v), want [%v]", all, err, paper)
		}
	})
	t.Run("success - a screening prop naming the paper is accepted", func(t *testing.T) {
		content := &v1.Prop{TopicId: topic.GetId(), Type: v1.Prop_PaperScreen, Subject: &v1.PropSubject{PaperId: paper.GetId()}}
		interp, sig := ada.Sign(t, storetest.Origin, content)
		prop := &v1.PropSigned{Id: store.NewID(store.PropID), Recorded: timestamppb.New(fabrictest.SignedAt), AuthorId: ada.id, Content: content, Interpretation: interp, UserSignature: sig}
		if err := cs.CreateProp(ctx, ada.id, prop); err != nil {
			t.Fatalf("CreateProp: %v", err)
		}
	})
	t.Run("error - the same id twice is AlreadyExists", func(t *testing.T) {
		assertKind(t, s.CreatePaper(ctx, paper), store.AlreadyExists)
	})
	t.Run("error - a topic with no channel is InvalidContent to write and NotFound to read", func(t *testing.T) {
		gone := store.NewID(store.TopicID)
		assertKind(t, s.CreatePaper(ctx, &v1.Paper{Id: store.NewID(store.PaperID), TopicId: gone, PublicationId: pub.GetId()}), store.InvalidContent)
		_, err := s.ListPapers(ctx, gone)
		assertKind(t, err, store.NotFound)
		_, err = s.GetPaper(ctx, topic.GetId(), store.NewID(store.PaperID))
		assertKind(t, err, store.NotFound)
	})
}
