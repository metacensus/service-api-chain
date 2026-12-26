package gateway

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/hyperledger/fabric-protos-go-apiv2/gateway"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	v1 "github.com/metacensus/library-api/go/metacensus/v1"
	"github.com/metacensus/library-api/go/signing"
	"github.com/metacensus/library-api/go/store"
	"github.com/metacensus/library-api/go/store/storetest"

	"github.com/metacensus/service-api-chain/internal/chaincode"
	"github.com/metacensus/service-api-chain/internal/channels"
	"github.com/metacensus/service-api-chain/internal/fabrictest"
	"github.com/metacensus/service-api-chain/internal/ledger/memkv"
	"github.com/metacensus/service-api-chain/internal/wire"
)

var policy = signing.ParticipantPolicy(storetest.Origin)

// network is Fabric in process: a memkv per channel, failures surfaced as a
// peer surfaces them.
type network struct {
	mu     sync.Mutex
	states map[string]*memkv.Store
}

// unsigned is a store over the network, its papers and publications unsigned.
func (n *network) unsigned() unsignedPapers {
	return unsignedPapers{newStore(n.contract, n.create).(*chainStore)}
}

func newNetwork() *network {
	n := &network{states: map[string]*memkv.Store{}}
	for _, ch := range channels.Fixed {
		n.states[ch] = memkv.New()
	}
	return n
}

func (n *network) create(_ context.Context, channel string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if _, ok := n.states[channel]; !ok {
		n.states[channel] = memkv.New()
	}
	return nil
}

func (n *network) state(channel string) *memkv.Store {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.states[channel]
}

func (n *network) contract(channel string) invoker { return channelContract{n: n, channel: channel} }

type channelContract struct {
	n       *network
	channel string
}

func (c channelContract) Submit(_ context.Context, name string, args [][]byte) ([]byte, error) {
	return c.n.invoke(c.channel, name, args)
}

func (c channelContract) Evaluate(_ context.Context, name string, args [][]byte) ([]byte, error) {
	return c.n.invoke(c.channel, name, args)
}

func (n *network) invoke(channel, name string, args [][]byte) (out []byte, err error) {
	state := n.state(channel)
	if state == nil {
		return nil, noSuchChannel(channel)
	}
	err = state.Invoke(func(tx *memkv.Tx) (err error) {
		out, err = chaincode.Dispatch(tx, chaincode.Remote(n.queryFrom(channel)), policy, name, args)
		return err
	})
	if err != nil {
		return nil, peerError(err)
	}
	return out, nil
}

// queryFrom is the cross-channel query of a chaincode running on channel. A
// chaincode cannot invoke itself on the channel it runs on, so a query of that
// channel is refused.
func (n *network) queryFrom(channel string) func(channel, fn string, args ...string) ([]byte, error) {
	return func(target, fn string, args ...string) ([]byte, error) {
		if target == channel {
			return nil, fmt.Errorf("%s on %s: cannot query the channel it runs on", fn, target)
		}
		tx := n.state(target).Begin()
		return chaincode.Dispatch(tx, chaincode.Remote(n.queryFrom(target)), policy, fn, wire.EncodeStrings(args...))
	}
}

func peerError(err error) error {
	s, derr := status.New(codes.Aborted, "failed to endorse transaction, see attached details for more info").
		WithDetails(&gateway.ErrorDetail{Message: "chaincode response 500, " + wire.ErrorMessage(err)})
	if derr != nil {
		return derr
	}
	return s.Err()
}

func TestConformance(t *testing.T) {
	n := newNetwork()
	storetest.Run(t, storetest.Harness{
		Open: func(*testing.T) store.Store { return newStore(n.contract, n.create) },
		Unsigned: func(*testing.T) store.Unsigned {
			return n.unsigned()
		},
		Signatures:                storetest.Hard,
		RefusesForeignTopicAuthor: true,
	})
	storetest.RunUnsigned(t, storetest.UnsignedHarness{
		Open: func(t *testing.T) store.Unsigned {
			return n.unsigned()
		},
	})
}

// noSuchChannel is the gateway's refusal to evaluate on a channel the peer has
// not joined, in the peer's words (TestStore_NoSuchChannel pins them).
func noSuchChannel(channel string) error {
	return status.Errorf(codes.Unavailable, "failed to get config for channel [%s]: could not get last config for channel %s", channel, channel)
}

// FindPublicationByIdentifiers passes over an identifier with no scheme or no
// value, and finds nothing for an empty list, through the gateway and the
// chaincode: storetest holds neither case.
func TestStore_FindPublicationByIdentifiers(t *testing.T) {
	n := newNetwork()
	s := n.unsigned()
	ctx := t.Context()
	doi := &v1.Identifier{Scheme: v1.Identifier_Doi, Value: "10.1/x"}
	pub := &v1.Publication{Id: store.NewID(store.PublicationID), Identifiers: []*v1.Identifier{doi}}
	if err := s.CreatePublication(ctx, pub); err != nil {
		t.Fatal(err)
	}

	got, err := s.FindPublicationByIdentifiers(ctx, []*v1.Identifier{
		{Scheme: v1.Identifier_Unspecified, Value: "x"},
		{Scheme: v1.Identifier_Pmid},
		doi,
	})
	if err != nil {
		t.Fatalf("find by [unspecified, empty pmid, doi]: %v", err)
	}
	if got.GetId() != pub.GetId() {
		t.Errorf("found %q, want %q", got.GetId(), pub.GetId())
	}

	if _, err := s.FindPublicationByIdentifiers(ctx, nil); store.KindOf(err) != store.NotFound {
		t.Errorf("empty list: Kind = %q, want NotFound: %v", store.KindOf(err), err)
	}
}

func TestNetwork_Authenticate(t *testing.T) {
	n := newNetwork()
	s := newStore(n.contract, n.create)
	ada, eve := fabrictest.NewPerson(t), fabrictest.NewPerson(t)
	id := store.NewID(store.UserID)
	if err := createAccount(t.Context(), s, ada.User(t, storetest.Origin, id, "ada@example.invalid"), ada.PublicKey); err != nil {
		t.Fatal(err)
	}
	challenge := []byte("login challenge")
	const verified = signing.FlagUP | signing.FlagUV
	tests := []struct {
		name     string
		keyIDs   []string
		signer   fabrictest.Person
		flags    byte
		want     string
		wantKind store.Kind
	}{
		{name: "success - enrolled key", keyIDs: []string{eve.KeyID, ada.KeyID}, signer: ada, flags: verified, want: id},
		{name: "error - unknown key", keyIDs: []string{eve.KeyID}, signer: eve, flags: verified, wantKind: store.Unauthenticated},
		{name: "error - no user verification", keyIDs: []string{ada.KeyID}, signer: ada, flags: signing.FlagUP, wantKind: store.Unauthenticated},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertion := tt.signer.Assert(t, signing.TypeGet, storetest.Origin, challenge, tt.flags)
			got, err := s.(*chainStore).Authenticate(t.Context(), tt.keyIDs, challenge, assertion)
			if k := store.KindOf(err); k != tt.wantKind {
				t.Fatalf("Kind = %q (err %v), want %q", k, err, tt.wantKind)
			}
			if got != tt.want {
				t.Errorf("user = %q, want %q", got, tt.want)
			}
		})
	}
}

// A key's revocation reaches a write on another channel: GetKey carries it
// from metacensus.users to the topic write the revoked key signs.
func TestNetwork_KeyRevocation(t *testing.T) {
	n := newNetwork()
	s := newStore(n.contract, n.create).(*chainStore)
	ada, phone, tablet := fabrictest.NewPerson(t), fabrictest.NewPerson(t), fabrictest.NewPerson(t)
	adaID := store.NewID(store.UserID)
	if err := createAccount(t.Context(), s, ada.User(t, storetest.Origin, adaID, "ada@example.invalid"), ada.PublicKey); err != nil {
		t.Fatal(err)
	}
	for _, device := range []fabrictest.Person{phone, tablet} {
		enrolled := &v1.Key{PublicKey: device.PublicKey, CredentialId: device.KeyID, UserId: adaID}
		interp, sig := ada.Sign(t, storetest.Origin, enrolled)
		_, possession := device.Sign(t, storetest.Origin, enrolled)
		key := &v1.KeySigned{Id: store.NewID(store.KeyID), Recorded: sig.GetTime(), Content: enrolled, Interpretation: interp, UserSignature: sig}
		if err := s.EnrollKey(t.Context(), adaID, key, possession); err != nil {
			t.Fatal(err)
		}
	}
	revoked := &v1.KeyRevocation{KeyIds: []string{phone.KeyID}, UserId: adaID}
	interp, sig := ada.Sign(t, storetest.Origin, revoked)
	if err := s.CreateKeyRevocation(t.Context(), adaID, &v1.KeyRevocationSigned{Id: store.NewID(store.KeyRevocationID), Recorded: sig.GetTime(), Content: revoked, Interpretation: interp, UserSignature: sig}); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name   string
		signer fabrictest.Person
		want   store.Kind
	}{
		{name: "success - a live key of the account", signer: ada},
		{name: "error - the revoked key", signer: phone, want: store.Unauthenticated},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			content := &v1.Topic{Name: "a topic", Description: "a topic"}
			interp, sig := tt.signer.Sign(t, storetest.Origin, content)
			topic := &v1.TopicSigned{Id: store.NewID(store.TopicID), Recorded: sig.GetTime(), AuthorId: adaID, Content: content, Interpretation: interp, UserSignature: sig}
			assertKind(t, s.CreateTopic(t.Context(), adaID, topic), tt.want)
		})
	}
}
