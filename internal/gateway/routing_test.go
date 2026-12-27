package gateway

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	v1 "github.com/metacensus/library-api/go/metacensus/v1"
	"github.com/metacensus/library-api/go/store"

	"github.com/metacensus/service-api-chain/internal/channels"
	"github.com/metacensus/service-api-chain/internal/wire"
)

func TestRouting(t *testing.T) {
	tests := []struct {
		name    string
		call    func(s store.Store) error
		channel string
		method  string
		// authorizes is a signed write on a channel other than
		// metacensus.users, which submits AuthorizeWrite there first.
		authorizes bool
	}{
		{name: "CreateAccount on the users channel", channel: channels.Users, method: wire.CreateAccount,
			call: func(s store.Store) error { return createAccount(t.Context(), s, user, "pub") }},
		{name: "EnrollKey on the users channel", channel: channels.Users, method: wire.EnrollKey,
			call: func(s store.Store) error { return s.EnrollKey(t.Context(), "u1", key, possession) }},
		{name: "ListKeys on the users channel", channel: channels.Users, method: wire.ListKeys,
			call: func(s store.Store) error { _, err := s.ListKeys(t.Context(), "u1"); return err }},
		{name: "ListCredentials on the users channel", channel: channels.Users, method: wire.ListCredentials,
			call: func(s store.Store) error { _, err := s.ListCredentials(t.Context(), "u1"); return err }},
		{name: "CreateKeyRevocation on the users channel", channel: channels.Users, method: wire.CreateKeyRevocation,
			call: func(s store.Store) error { return s.(*chainStore).CreateKeyRevocation(t.Context(), "u1", revocation) }},
		{name: "ListKeyRevocations on the users channel", channel: channels.Users, method: wire.ListKeyRevocations,
			call: func(s store.Store) error {
				_, err := s.(*chainStore).ListKeyRevocations(t.Context(), "u1")
				return err
			}},
		{name: "GetUser on the users channel", channel: channels.Users, method: wire.GetUser,
			call: func(s store.Store) error { _, err := s.GetUser(t.Context(), "u1"); return err }},
		{name: "GetTopic on the topics channel", channel: channels.Topics, method: wire.GetTopic,
			call: func(s store.Store) error { _, err := s.GetTopic(t.Context(), topicID); return err }},
		{name: "CreateTopic on the topics channel", channel: channels.Topics, method: wire.CreateTopic, authorizes: true,
			call: func(s store.Store) error { return s.CreateTopic(t.Context(), "u1", topic) }},
		{name: "ListTopics on the topics channel", channel: channels.Topics, method: wire.ListTopics,
			call: func(s store.Store) error { _, err := s.ListTopics(t.Context()); return err }},
		{name: "CreateProp on the topic's channel", channel: topicChannel, method: wire.CreateProp, authorizes: true,
			call: func(s store.Store) error { return s.CreateProp(t.Context(), "u1", prop) }},
		{name: "CreateProtocolRegistration on the topic's channel", channel: topicChannel, method: wire.CreateProtocolRegistration, authorizes: true,
			call: func(s store.Store) error {
				return s.(*chainStore).CreateProtocolRegistration(t.Context(), "u1", registration)
			}},
		{name: "ListProtocolRegistrations on the topic's channel", channel: topicChannel, method: wire.ListProtocolRegistrations,
			call: func(s store.Store) error {
				_, err := s.(*chainStore).ListProtocolRegistrations(t.Context(), topicID, protocolID)
				return err
			}},
		{name: "SetVote on the topic's channel", channel: topicChannel, method: wire.SetVote, authorizes: true,
			call: func(s store.Store) error { return s.SetVote(t.Context(), "u1", vote) }},
		{name: "GetProp on the topic's channel", channel: topicChannel, method: wire.GetProp,
			call: func(s store.Store) error { _, err := s.GetProp(t.Context(), topicID, propID); return err }},
		{name: "ListProps on the topic's channel", channel: topicChannel, method: wire.ListProps,
			call: func(s store.Store) error { _, err := s.ListProps(t.Context(), topicID); return err }},
		{name: "ListVotes on the topic's channel", channel: topicChannel, method: wire.ListVotes,
			call: func(s store.Store) error { _, err := s.ListVotes(t.Context(), topicID, propID); return err }},
		{name: "ListPapers on the topic's channel", channel: topicChannel, method: wire.ListPapers,
			call: func(s store.Store) error {
				_, err := unsignedPapers{s.(*chainStore)}.ListPapers(t.Context(), topicID)
				return err
			}},
	}
	for _, tt := range tests {
		t.Run("success - "+tt.name, func(t *testing.T) {
			n := &fakeNetwork{}
			// Every read decodes an empty record or list, which is the empty answer.
			if err := tt.call(newStore(n.contract, nil)); err != nil {
				t.Fatalf("err = %v", err)
			}
			want := []string{tt.channel}
			if tt.authorizes {
				want = []string{channels.Users, tt.channel}
				if calls := n.contracts[channels.Users].calls; len(calls) != 1 || calls[0].name != wire.AuthorizeWrite {
					t.Errorf("calls on %s = %+v, want one %s", channels.Users, calls, wire.AuthorizeWrite)
				}
			}
			if !slices.Equal(n.asked, want) {
				t.Fatalf("invoked on %q, want %q", n.asked, want)
			}
			if calls := n.contracts[tt.channel].calls; len(calls) != 1 || calls[0].name != tt.method {
				t.Errorf("calls = %+v, want one %s", calls, tt.method)
			}
		})
	}
}

func TestRouting_ListTopicVotes(t *testing.T) {
	for _, userID := range []string{"u1", ""} {
		t.Run("success - evaluates the topic and user "+strconv.Quote(userID)+" on the topic channel", func(t *testing.T) {
			f := &fakeContract{out: mustList(t, []*v1.VoteSigned{vote})}
			n := &fakeNetwork{contracts: map[string]*fakeContract{topicChannel: f}}
			got, err := newStore(n.contract, nil).ListTopicVotes(t.Context(), topicID, userID)
			if err != nil || len(got) != 1 {
				t.Fatalf("got (%v, %v), want the vote", got, err)
			}
			assertCall(t, f, false, wire.ListTopicVotes, wire.EncodeStrings(topicID, userID))
		})
	}

	t.Run("error - a provisioned channel without a topic is NotFound", func(t *testing.T) {
		n := newNetwork()
		if err := n.create(t.Context(), topicChannel); err != nil {
			t.Fatal(err)
		}
		_, err := newStore(n.contract, nil).ListTopicVotes(t.Context(), topicID, "u1")
		assertKind(t, err, store.NotFound)
	})
}

// Membership is derived from the topic's record, which metacensus.topics holds.
func TestRouting_Members(t *testing.T) {
	member := &v1.Member{Id: "u1"}
	tests := []struct {
		name   string
		out    []byte
		call   func(s store.Store) error
		method string
		args   [][]byte
	}{
		{name: "ListMembers", out: mustList(t, []*v1.Member{member}), method: wire.ListMembers, args: wire.EncodeStrings(topicID),
			call: func(s store.Store) error { _, err := s.ListMembers(t.Context(), topicID); return err }},
		{name: "GetMember", out: mustRecord(t, member), method: wire.GetMember, args: wire.EncodeStrings(topicID, "u1"),
			call: func(s store.Store) error { _, err := s.GetMember(t.Context(), topicID, "u1"); return err }},
		{name: "ListMemberTopics", out: mustList(t, []*v1.TopicSigned{topic}), method: wire.ListMemberTopics, args: wire.EncodeStrings("u1"),
			call: func(s store.Store) error { _, err := s.ListMemberTopics(t.Context(), "u1"); return err }},
	}
	for _, tt := range tests {
		t.Run("success - "+tt.name+" on the topics channel", func(t *testing.T) {
			f := &fakeContract{out: tt.out}
			n := &fakeNetwork{contracts: map[string]*fakeContract{channels.Topics: f}}
			if err := tt.call(newStore(n.contract, nil)); err != nil {
				t.Fatal(err)
			}
			if len(n.asked) != 1 || n.asked[0] != channels.Topics {
				t.Fatalf("invoked on %q, want [%q]", n.asked, channels.Topics)
			}
			assertCall(t, f, false, tt.method, tt.args)
		})
	}
}

// A publication's versions live beside it on metacensus.topics.
func TestRouting_PublicationVersions(t *testing.T) {
	version := &v1.PublicationVersion{Id: "v1", PublicationId: "p1"}
	tests := []struct {
		name   string
		out    []byte
		call   func(s *chainStore) error
		submit bool
		method string
		args   [][]byte
	}{
		{name: "CreatePublicationVersion", submit: true, method: wire.CreatePublicationVersion, args: [][]byte{mustRecord(t, version)},
			call: func(s *chainStore) error { return s.CreatePublicationVersion(t.Context(), version) }},
		{name: "GetPublicationVersion", out: mustRecord(t, version), method: wire.GetPublicationVersion, args: wire.EncodeStrings("v1"),
			call: func(s *chainStore) error { _, err := s.GetPublicationVersion(t.Context(), "v1"); return err }},
		{name: "ListPublicationVersions", out: mustList(t, []*v1.PublicationVersion{version}), method: wire.ListPublicationVersions, args: wire.EncodeStrings("p1"),
			call: func(s *chainStore) error { _, err := s.ListPublicationVersions(t.Context(), "p1"); return err }},
	}
	for _, tt := range tests {
		t.Run("success - "+tt.name+" on the topics channel", func(t *testing.T) {
			f := &fakeContract{out: tt.out}
			n := &fakeNetwork{contracts: map[string]*fakeContract{channels.Topics: f}}
			if err := tt.call(newStore(n.contract, nil).(*chainStore)); err != nil {
				t.Fatal(err)
			}
			if len(n.asked) != 1 || n.asked[0] != channels.Topics {
				t.Fatalf("invoked on %q, want [%q]", n.asked, channels.Topics)
			}
			assertCall(t, f, tt.submit, tt.method, tt.args)
		})
	}
}

func TestRouting_CreateTopic(t *testing.T) {
	t.Run("success - the record is authorized, its channel provisioned, then the record written on the topics channel", func(t *testing.T) {
		n := &fakeNetwork{}
		var order []string
		contract := func(ch string) invoker { order = append(order, "submit on "+ch); return n.contract(ch) }
		create := func(_ context.Context, ch string) error { order = append(order, "provision "+ch); return nil }
		if err := newStore(contract, create).CreateTopic(t.Context(), "u1", topic); err != nil {
			t.Fatal(err)
		}
		want := []string{"submit on " + channels.Users, "provision " + topicChannel, "submit on " + channels.Topics}
		if !slices.Equal(order, want) {
			t.Errorf("order = %q, want %q", order, want)
		}
	})

	t.Run("error - a failed provision writes nothing", func(t *testing.T) {
		n := &fakeNetwork{}
		create := func(context.Context, string) error { return context.DeadlineExceeded }
		err := newStore(n.contract, create).CreateTopic(t.Context(), "u1", topic)
		assertKind(t, err, store.Unavailable)
		if !slices.Equal(n.asked, []string{channels.Users}) {
			t.Errorf("invoked on %q, want the authorization alone", n.asked)
		}
	})

	t.Run("error - an id that is not a topic id is InvalidContent before anything runs", func(t *testing.T) {
		n := &fakeNetwork{}
		create := func(context.Context, string) error { t.Fatal("provisioned"); return nil }
		err := newStore(n.contract, create).CreateTopic(t.Context(), "u1", &v1.TopicSigned{Id: "elections"})
		assertKind(t, err, store.InvalidContent)
	})
}

func TestRouting_NoSuchTopic(t *testing.T) {
	const bad = "user:0192a642-817d-7a3e-a282-d7a282ebd482"
	tests := []struct {
		name string
		call func(s store.Store) error
		want store.Kind
	}{
		{name: "CreateProp", want: store.InvalidContent,
			call: func(s store.Store) error {
				return s.CreateProp(t.Context(), "u1", &v1.PropSigned{Id: propID, Content: &v1.Prop{TopicId: bad}})
			}},
		{name: "SetVote", want: store.InvalidContent,
			call: func(s store.Store) error {
				return s.SetVote(t.Context(), "u1", &v1.VoteSigned{Content: &v1.Vote{TopicId: bad, PropId: propID, UserId: "u1"}})
			}},
		{name: "GetProp", want: store.NotFound,
			call: func(s store.Store) error { _, err := s.GetProp(t.Context(), bad, propID); return err }},
		{name: "ListProps", want: store.NotFound,
			call: func(s store.Store) error { _, err := s.ListProps(t.Context(), bad); return err }},
		{name: "ListVotes", want: store.NotFound,
			call: func(s store.Store) error { _, err := s.ListVotes(t.Context(), bad, propID); return err }},
	}
	for _, tt := range tests {
		t.Run("error - "+tt.name, func(t *testing.T) {
			n := &fakeNetwork{}
			err := tt.call(newStore(n.contract, nil))
			assertKind(t, err, tt.want)
			if !errors.Is(err, store.InvalidContent) {
				t.Errorf("the cause (not a topic id) is lost: %v", err)
			}
			if len(n.asked) != 0 {
				t.Errorf("invoked on %q", n.asked)
			}
		})
	}
}

func TestRouting_MissingChannel(t *testing.T) {
	refusals := map[string]error{
		"evaluate": status.Error(codes.Unavailable, "failed to get config for channel [x]: could not get last config for channel x"),
		"submit":   status.Error(codes.FailedPrecondition, "no combination of peers can be derived which satisfy the endorsement policy: No metadata was found for chaincode store in channel x"),
	}
	tests := []struct {
		name    string
		refusal string
		on      string // the channel refusing
		call    func(s store.Store) error
		want    store.Kind
	}{
		{name: "CreateProp is InvalidContent", refusal: "submit", on: topicChannel, want: store.InvalidContent,
			call: func(s store.Store) error { return s.CreateProp(t.Context(), "u1", prop) }},
		{name: "SetVote is InvalidContent", refusal: "submit", on: topicChannel, want: store.InvalidContent,
			call: func(s store.Store) error { return s.SetVote(t.Context(), "u1", vote) }},
		{name: "GetProp is NotFound", refusal: "evaluate", on: topicChannel, want: store.NotFound,
			call: func(s store.Store) error { _, err := s.GetProp(t.Context(), topicID, propID); return err }},
		{name: "ListProps is NotFound", refusal: "evaluate", on: topicChannel, want: store.NotFound,
			call: func(s store.Store) error { _, err := s.ListProps(t.Context(), topicID); return err }},
		{name: "ListVotes is NotFound", refusal: "evaluate", on: topicChannel, want: store.NotFound,
			call: func(s store.Store) error { _, err := s.ListVotes(t.Context(), topicID, propID); return err }},
		{name: "ListPapers is NotFound", refusal: "evaluate", on: topicChannel, want: store.NotFound,
			call: func(s store.Store) error {
				_, err := unsignedPapers{s.(*chainStore)}.ListPapers(t.Context(), topicID)
				return err
			}},
		{name: "GetTopic on the topics channel stays Unavailable", refusal: "evaluate", on: channels.Topics, want: store.Unavailable,
			call: func(s store.Store) error { _, err := s.GetTopic(t.Context(), topicID); return err }},
		{name: "CreateAccount on the users channel stays unclassified", refusal: "submit", on: channels.Users, want: "",
			call: func(s store.Store) error { return createAccount(t.Context(), s, user, "pub") }},
	}
	for _, tt := range tests {
		t.Run("error - "+tt.name, func(t *testing.T) {
			f := &fakeContract{err: refusals[tt.refusal]}
			n := &fakeNetwork{contracts: map[string]*fakeContract{tt.on: f}}
			err := tt.call(newStore(n.contract, nil))
			assertKind(t, err, tt.want)
			if !errors.Is(err, refusals[tt.refusal]) {
				t.Errorf("the peer's refusal is lost: %v", err)
			}
		})
	}
}
