package gateway

import (
	"strings"
	"testing"
	"time"

	v1 "github.com/metacensus/library-api/go/metacensus/v1"
	"github.com/metacensus/library-api/go/store"
	"github.com/metacensus/library-api/go/store/storetest"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/metacensus/service-api-chain/internal/fabrictest"
)

type member struct {
	fabrictest.Person
	id string
}

func (m member) topic(t *testing.T, recorded time.Time) *v1.TopicSigned {
	t.Helper()
	content := &v1.Topic{Name: "a topic", Description: "described"}
	interp, sig := m.Sign(t, storetest.Origin, content)
	return &v1.TopicSigned{Id: store.NewID(store.TopicID), Recorded: timestamppb.New(recorded), AuthorId: m.id, Content: content, Interpretation: interp, UserSignature: sig}
}

func (m member) prop(t *testing.T, topicID string) *v1.PropSigned {
	t.Helper()
	content := &v1.Prop{TopicId: topicID, Type: v1.Prop_Statement, Description: "a prop"}
	interp, sig := m.Sign(t, storetest.Origin, content)
	return &v1.PropSigned{Id: store.NewID(store.PropID), Recorded: timestamppb.New(fabrictest.SignedAt), AuthorId: m.id, Content: content, Interpretation: interp, UserSignature: sig}
}

func (m member) vote(t *testing.T, topicID, propID string) *v1.VoteSigned {
	t.Helper()
	content := &v1.Vote{TopicId: topicID, PropId: propID, UserId: m.id, Position: v1.Vote_For}
	interp, sig := m.Sign(t, storetest.Origin, content)
	return &v1.VoteSigned{Recorded: timestamppb.New(fabrictest.SignedAt), Content: content, Interpretation: interp, UserSignature: sig}
}

// TestNetwork_TopicReads runs the reads that cross channels through the
// gateway's real encoding and the chaincode's real dispatch, over a memkv per
// channel: the topics channel reads a topic author's key from the users channel
// as a peer does.
func TestNetwork_TopicReads(t *testing.T) {
	n := newNetwork()
	s := newStore(n.contract, n.create)
	ctx := t.Context()

	enrol := func(name string) member {
		p := fabrictest.NewPerson(t)
		u := p.User(t, storetest.Origin, store.NewID(store.UserID), name+"@example.test")
		if err := s.(userCreator).CreateUser(ctx, u, p.PublicKey); err != nil {
			t.Fatalf("enrol %s: %v", name, err)
		}
		return member{Person: p, id: u.GetId()}
	}
	ada, bob := enrol("ada"), enrol("bob")

	recorded := time.Unix(1_700_000_000, 0).UTC()
	create := func(m member) *v1.TopicSigned {
		rec := m.topic(t, recorded)
		if err := s.CreateTopic(ctx, m.id, rec); err != nil {
			t.Fatalf("CreateTopic: %v", err)
		}
		return rec
	}
	adas, adas2, bobs := create(ada), create(ada), create(bob)

	prop := ada.prop(t, adas.GetId())
	if err := s.CreateProp(ctx, ada.id, prop); err != nil {
		t.Fatal(err)
	}
	adaVote, bobVote := ada.vote(t, adas.GetId(), prop.GetId()), bob.vote(t, adas.GetId(), prop.GetId())
	for m, v := range map[string]*v1.VoteSigned{ada.id: adaVote, bob.id: bobVote} {
		if err := s.SetVote(ctx, m, v); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("success - ListTopicVotes names one user's votes, or all", func(t *testing.T) {
		mine, err := s.ListTopicVotes(ctx, adas.GetId(), ada.id)
		if err != nil || len(mine) != 1 || mine[0].GetContent().GetUserId() != ada.id {
			t.Fatalf("one user: got (%v, %v)", mine, err)
		}
		all, err := s.ListTopicVotes(ctx, adas.GetId(), "")
		if err != nil || len(all) != 2 {
			t.Fatalf("every vote: got (%v, %v)", all, err)
		}
	})
	t.Run("error - ListTopicVotes of a topic with no channel is NotFound", func(t *testing.T) {
		_, err := s.ListTopicVotes(ctx, store.NewID(store.TopicID), "")
		assertKind(t, err, store.NotFound)
	})
	t.Run("success - a topic's author is its member, joined when it was recorded", func(t *testing.T) {
		got, err := s.ListMembers(ctx, adas.GetId())
		want := &v1.Member{Id: ada.id, Joined: timestamppb.New(recorded)}
		if err != nil || len(got) != 1 || !proto.Equal(got[0], want) {
			t.Fatalf("ListMembers: got (%v, %v), want [%v]", got, err, want)
		}
		one, err := s.GetMember(ctx, adas.GetId(), ada.id)
		if err != nil || !proto.Equal(one, want) {
			t.Fatalf("GetMember: got (%v, %v), want %v", one, err, want)
		}
	})
	t.Run("error - GetMember of a non-member and ListMembers of an unknown topic are NotFound", func(t *testing.T) {
		_, err := s.GetMember(ctx, adas.GetId(), bob.id)
		assertKind(t, err, store.NotFound)
		_, err = s.ListMembers(ctx, store.NewID(store.TopicID))
		assertKind(t, err, store.NotFound)
	})
	t.Run("success - ListMemberTopics holds a member's topics only", func(t *testing.T) {
		got, err := s.ListMemberTopics(ctx, ada.id)
		if err != nil || len(got) != 2 {
			t.Fatalf("ada: got (%v, %v), want two topics", got, err)
		}
		ids := map[string]bool{got[0].GetId(): true, got[1].GetId(): true}
		if !ids[adas.GetId()] || !ids[adas2.GetId()] {
			t.Errorf("ada's topics = %v, want %s and %s", ids, adas.GetId(), adas2.GetId())
		}
		got, err = s.ListMemberTopics(ctx, bob.id)
		if err != nil || len(got) != 1 || got[0].GetId() != bobs.GetId() {
			t.Fatalf("bob: got (%v, %v), want his topic", got, err)
		}
		got, err = s.ListMemberTopics(ctx, store.NewID(store.UserID))
		if err != nil || len(got) != 0 {
			t.Fatalf("a user in no topic: got (%v, %v), want none", got, err)
		}
	})
}

// registration signs a registration of the draft whose digest repeats the
// byte pair draft: two registrations of one protocol are two drafts.
func (m member) registration(t *testing.T, topicID, protocolID, draft string) *v1.ProtocolRegistrationSigned {
	t.Helper()
	content := &v1.ProtocolRegistration{TopicId: topicID, ProtocolId: protocolID, ProtocolSha256: "sha256:" + strings.Repeat(draft, 32)}
	interp, sig := m.Sign(t, storetest.Origin, content)
	return &v1.ProtocolRegistrationSigned{Id: store.NewID(store.ProtocolRegistrationID), Recorded: timestamppb.New(fabrictest.SignedAt), AuthorId: m.id, Content: content, Interpretation: interp, UserSignature: sig}
}

// TestNetwork_ProtocolRegistrations runs a registration through the gateway's
// real encoding and the chaincode's real dispatch: the topic channel reads the
// topic's members from metacensus.topics and the signer's key from
// metacensus.users, as a peer does.
func TestNetwork_ProtocolRegistrations(t *testing.T) {
	n := newNetwork()
	s := newStore(n.contract, n.create).(*chainStore)
	ctx := t.Context()
	enrol := func(name string) member {
		p := fabrictest.NewPerson(t)
		u := p.User(t, storetest.Origin, store.NewID(store.UserID), name+"@example.test")
		if err := s.EnrollUser(ctx, u, p.PublicKey, "hash"); err != nil {
			t.Fatalf("enrol %s: %v", name, err)
		}
		return member{Person: p, id: u.GetId()}
	}
	ada, bob := enrol("ada"), enrol("bob")
	topic := ada.topic(t, time.Unix(1_700_000_000, 0).UTC())
	if err := s.CreateTopic(ctx, ada.id, topic); err != nil {
		t.Fatal(err)
	}
	topicID, protocolID := topic.GetId(), store.NewID(store.ProtocolID)

	first, second := ada.registration(t, topicID, protocolID, "ab"), ada.registration(t, topicID, protocolID, "cd")
	other := ada.registration(t, topicID, store.NewID(store.ProtocolID), "ab")
	for _, rec := range []*v1.ProtocolRegistrationSigned{second, first, other} {
		if err := s.CreateProtocolRegistration(ctx, ada.id, rec); err != nil {
			t.Fatalf("CreateProtocolRegistration: %v", err)
		}
	}

	t.Run("success - a protocol's registrations come back oldest first, without another protocol's", func(t *testing.T) {
		got, err := s.ListProtocolRegistrations(ctx, topicID, protocolID)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 2 || got[0].GetId() != first.GetId() || got[1].GetId() != second.GetId() {
			t.Fatalf("got %v, want [%s %s]", got, first.GetId(), second.GetId())
		}
		if !proto.Equal(got[0].GetContent(), first.GetContent()) || got[0].GetAuthorId() != ada.id {
			t.Errorf("got %v, want the record written", got[0])
		}
	})
	t.Run("success - a protocol with none is empty", func(t *testing.T) {
		got, err := s.ListProtocolRegistrations(ctx, topicID, store.NewID(store.ProtocolID))
		if err != nil || len(got) != 0 {
			t.Fatalf("got (%v, %v), want empty", got, err)
		}
	})
	t.Run("error - the same id twice is AlreadyExists", func(t *testing.T) {
		assertKind(t, s.CreateProtocolRegistration(ctx, ada.id, first), store.AlreadyExists)
	})
	t.Run("error - a caller who is not a member is InvalidContent", func(t *testing.T) {
		assertKind(t, s.CreateProtocolRegistration(ctx, bob.id, bob.registration(t, topicID, protocolID, "ab")), store.InvalidContent)
	})
	t.Run("error - a topic with no channel is InvalidContent to write and NotFound to list", func(t *testing.T) {
		gone := store.NewID(store.TopicID)
		assertKind(t, s.CreateProtocolRegistration(ctx, ada.id, ada.registration(t, gone, protocolID, "ab")), store.InvalidContent)
		_, err := s.ListProtocolRegistrations(ctx, gone, protocolID)
		assertKind(t, err, store.NotFound)
	})
}
