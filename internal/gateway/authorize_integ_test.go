//go:build integration

package gateway

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/hyperledger/fabric-gateway/pkg/client"
	"github.com/hyperledger/fabric-protos-go-apiv2/peer"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/metacensus/library-api/go/metacensus/v1"
	"github.com/metacensus/library-api/go/store"
	"github.com/metacensus/library-api/go/store/storetest"

	"github.com/metacensus/service-api-chain/internal/channels"
	"github.com/metacensus/service-api-chain/internal/fabrictest"
	"github.com/metacensus/service-api-chain/internal/ledger"
	"github.com/metacensus/service-api-chain/internal/wire"
)

// overFabric is the store TestMain connects to Microfab.
var overFabric *chainStore

// OverFabric hands the tests of this package the store TestMain connected.
func OverFabric(st store.Store) { overFabric = st.(*chainStore) }

// interleaving is s with each submit of name endorsed, then between run, then
// committed: what between commits lands after the endorsement and before the
// commit.
func interleaving(s *chainStore, name string, between func(context.Context) error) *chainStore {
	return &chainStore{provision: s.provision, contract: func(channel string) invoker {
		return interleaved{contractInvoker: s.contract(channel).(contractInvoker), name: name, between: between}
	}}
}

type interleaved struct {
	contractInvoker
	name    string
	between func(context.Context) error
}

func (i interleaved) Submit(ctx context.Context, name string, args [][]byte) ([]byte, error) {
	if name != i.name {
		return i.contractInvoker.Submit(ctx, name, args)
	}
	proposal, err := i.c.NewProposal(name, client.WithBytesArguments(args...))
	if err != nil {
		return nil, err
	}
	tx, err := proposal.EndorseWithContext(ctx)
	if err != nil {
		return nil, err
	}
	if err := i.between(ctx); err != nil {
		return nil, fmt.Errorf("between the endorsement and the commit of %s: %w", name, err)
	}
	commit, err := tx.SubmitWithContext(ctx)
	if err != nil {
		return nil, err
	}
	status, err := commit.StatusWithContext(ctx)
	if err != nil {
		return nil, err
	}
	if !status.Successful {
		return nil, fmt.Errorf("transaction %s failed to commit with %s: %w", status.TransactionID, status.Code, &client.CommitError{TransactionID: status.TransactionID, Code: status.Code})
	}
	return tx.Result(), nil
}

// A topic write is ordered by its authorization on metacensus.users: an
// authorization racing its key's revocation is refused, a write without one is
// refused, and a write authorized while its key was live lands.
func TestStore_AuthorizedWrites(t *testing.T) {
	s := overFabric
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	ada, phone, tablet, laptop := fabrictest.NewPerson(t), fabrictest.NewPerson(t), fabrictest.NewPerson(t), fabrictest.NewPerson(t)
	adaID := store.NewID(store.UserID)
	if err := createAccount(ctx, s, ada.User(t, storetest.Origin, adaID, fabrictest.Unique("ada")+"@"+storetest.RPID), ada.PublicKey); err != nil {
		t.Fatalf("enrol: %v", err)
	}
	enrollDevices(t, s, ada, adaID, phone, tablet, laptop)
	revoke := func(key fabrictest.Person) func(context.Context) error {
		rec := revocationOf(t, ada, adaID, key)
		return func(ctx context.Context) error { return s.CreateKeyRevocation(ctx, adaID, rec) }
	}
	topic := member{Person: ada, id: adaID}.topic(t, fabrictest.SignedAt)
	if err := s.CreateTopic(ctx, adaID, topic); err != nil {
		t.Fatalf("CreateTopic: %v", err)
	}
	propBy := func(signer fabrictest.Person) *v1.PropSigned {
		content := &v1.Prop{TopicId: topic.GetId(), Type: v1.Prop_Statement, Description: "a prop"}
		interp, sig := signer.Sign(t, storetest.Origin, content)
		return &v1.PropSigned{Id: store.NewID(store.PropID), Recorded: timestamppb.New(fabrictest.SignedAt), AuthorId: adaID, Content: content, Interpretation: interp, UserSignature: sig}
	}
	topicChannel := onTopic(topic.GetId())

	t.Run("error - an authorization endorsed before its key's revocation and committed after it is Unauthenticated", func(t *testing.T) {
		content := &v1.Topic{Name: "raced", Description: "raced"}
		interp, sig := phone.Sign(t, storetest.Origin, content)
		raced := &v1.TopicSigned{Id: store.NewID(store.TopicID), Recorded: timestamppb.New(fabrictest.SignedAt), AuthorId: adaID, Content: content, Interpretation: interp, UserSignature: sig}

		err := interleaving(s, wire.AuthorizeWrite, revoke(phone)).CreateTopic(ctx, adaID, raced)
		var commit *client.CommitError
		if !errors.As(err, &commit) || commit.Code != peer.TxValidationCode_MVCC_READ_CONFLICT {
			t.Errorf("the authorization did not fail with MVCC_READ_CONFLICT: %v", err)
		}
		assertKind(t, err, store.Unauthenticated)
		if _, err := s.GetTopic(ctx, raced.GetId()); store.KindOf(err) != store.NotFound {
			t.Errorf("GetTopic: Kind = %q, want NotFound: %v", store.KindOf(err), err)
		}
		if _, err := s.ListProps(ctx, raced.GetId()); store.KindOf(err) != store.NotFound {
			t.Errorf("the topic's channel was provisioned: ListProps Kind = %q, want NotFound: %v", store.KindOf(err), err)
		}
	})

	t.Run("error - a write with no authorization is Unauthenticated", func(t *testing.T) {
		assertKind(t, s.write(ctx, topicChannel, wire.CreateProp, adaID, propBy(ada)), store.Unauthenticated)
	})

	t.Run("error - a write under an authorization naming another key is Unauthenticated", func(t *testing.T) {
		prop := propBy(ada)
		digest, err := ledger.Digest(prop)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.submit(ctx, on(channels.Users), wire.AuthorizeWrite, wire.EncodeStrings(adaID, tablet.KeyID, digest)); err != nil {
			t.Fatalf("AuthorizeWrite by another key: %v", err)
		}
		assertKind(t, s.write(ctx, topicChannel, wire.CreateProp, adaID, prop), store.Unauthenticated)
	})

	t.Run("success - a write authorized before its key's revocation lands after it", func(t *testing.T) {
		prop := propBy(laptop)
		if err := interleaving(s, wire.CreateProp, revoke(laptop)).CreateProp(ctx, adaID, prop); err != nil {
			t.Fatalf("CreateProp: %v", err)
		}
		if _, err := s.GetProp(ctx, topic.GetId(), prop.GetId()); err != nil {
			t.Errorf("GetProp: %v", err)
		}
	})
}
