//go:build integration

package gateway_test

import (
	"context"
	"fmt"
	"log"
	"net"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/hyperledger/fabric-chaincode-go/v2/shim"
	pb "github.com/hyperledger/fabric-protos-go-apiv2/peer"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/metacensus/library-api/go/metacensus/v1"
	"github.com/metacensus/library-api/go/signing"
	"github.com/metacensus/library-api/go/store"
	"github.com/metacensus/library-api/go/store/storetest"

	"github.com/metacensus/service-api-chain/internal/chaincode"
	"github.com/metacensus/service-api-chain/internal/fabrictest"
	"github.com/metacensus/service-api-chain/internal/gateway"
)

var (
	perTopic         store.Store
	perTopicUnsigned store.Unsigned
)

// registrations is the protocol registrations the gateway serves until
// store.Store declares them.
type registrations interface {
	CreateProtocolRegistration(ctx context.Context, callerID string, record *v1.ProtocolRegistrationSigned) error
	ListProtocolRegistrations(ctx context.Context, topicID, protocolID string) ([]*v1.ProtocolRegistrationSigned, error)
}

func TestMain(m *testing.M) {
	os.Exit(run(m))
}

func run(m *testing.M) int {
	ctx := context.Background()

	// The port is chosen first: the container is told which host port to reach.
	lis, err := net.Listen("tcp", ":0")
	if err != nil {
		log.Printf("listen for the chaincode server: %v", err)
		return 1
	}
	port := lis.Addr().(*net.TCPAddr).Port

	f, err := fabrictest.Start(ctx, port)
	if err != nil {
		log.Printf("start Fabric: %v", err)
		return 1
	}

	srv := grpc.NewServer()
	defer srv.Stop()
	name, pkgID, err := deployInProcess(ctx, f, srv, lis, port)
	if err != nil {
		log.Printf("deploy: %v", err)
		f.Close(ctx)
		return 1
	}
	st, unsigned, closeStore, err := gateway.Connect(f.Options(name), f.Provisioner(name, pkgID))
	if err != nil {
		log.Printf("connect: %v", err)
		f.Close(ctx)
		return 1
	}
	defer func() { _ = closeStore() }()
	perTopic, perTopicUnsigned = st, unsigned

	return f.Run(m)
}

// deployInProcess serves the chaincode from this process and defines it; the
// returned pkgID is what topic channels define.
func deployInProcess(ctx context.Context, f *fabrictest.Fab, srv *grpc.Server, lis net.Listener, port int) (name, pkgID string, err error) {
	name = fabrictest.Unique("inproc")
	pkg, pkgID, err := fabrictest.Pack(name, net.JoinHostPort(fabrictest.HostAlias, strconv.Itoa(port)))
	if err != nil {
		return "", "", err
	}
	pb.RegisterChaincodeServer(srv, &shim.ChaincodeServer{
		CCID: pkgID,
		CC:   chaincode.New(signing.ParticipantPolicy(storetest.Origin), name),
	})
	go func() { _ = srv.Serve(lis) }()
	return name, pkgID, f.Define(ctx, name, pkg, pkgID)
}

func TestStore_Conformance(t *testing.T) {
	storetest.Run(t, storetest.Harness{
		Open:                      func(t *testing.T) store.Store { return perTopic },
		Unsigned:                  func(t *testing.T) store.Unsigned { return perTopicUnsigned },
		Signatures:                storetest.Hard,
		RefusesForeignTopicAuthor: true,
	})
}

func TestStore_NoSuchChannel(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	topicID, propID := store.NewID(store.TopicID), store.NewID(store.PropID)

	t.Run("error - GetProp is NotFound", func(t *testing.T) {
		_, err := perTopic.GetProp(ctx, topicID, propID)
		if store.KindOf(err) != store.NotFound {
			t.Errorf("Kind = %q, want NotFound: %v", store.KindOf(err), err)
		}
	})
	t.Run("error - ListProps is NotFound", func(t *testing.T) {
		_, err := perTopic.ListProps(ctx, topicID)
		if store.KindOf(err) != store.NotFound {
			t.Errorf("Kind = %q, want NotFound: %v", store.KindOf(err), err)
		}
	})
	t.Run("error - ListProtocolRegistrations is NotFound", func(t *testing.T) {
		_, err := perTopic.(registrations).ListProtocolRegistrations(ctx, topicID, store.NewID(store.ProtocolID))
		if store.KindOf(err) != store.NotFound {
			t.Errorf("Kind = %q, want NotFound: %v", store.KindOf(err), err)
		}
	})
	t.Run("error - a protocol registration is InvalidContent", func(t *testing.T) {
		p := fabrictest.NewPerson(t)
		content := &v1.ProtocolRegistration{TopicId: topicID, ProtocolId: store.NewID(store.ProtocolID)}
		interp, sig := p.Sign(t, storetest.Origin, content)
		rec := &v1.ProtocolRegistrationSigned{Id: store.NewID(store.ProtocolRegistrationID), AuthorId: "user:nobody", Content: content, Interpretation: interp, UserSignature: sig}
		err := perTopic.(registrations).CreateProtocolRegistration(ctx, "user:nobody", rec)
		if store.KindOf(err) != store.InvalidContent {
			t.Errorf("Kind = %q, want InvalidContent: %v", store.KindOf(err), err)
		}
	})
	t.Run("error - a vote is InvalidContent", func(t *testing.T) {
		p := fabrictest.NewPerson(t)
		content := &v1.Vote{TopicId: topicID, PropId: propID, UserId: "user:nobody", Position: v1.Vote_For}
		interp, sig := p.Sign(t, storetest.Origin, content)
		err := perTopic.SetVote(ctx, "user:nobody", &v1.VoteSigned{Content: content, Interpretation: interp, UserSignature: sig})
		if store.KindOf(err) != store.InvalidContent {
			t.Errorf("Kind = %q, want InvalidContent: %v", store.KindOf(err), err)
		}
	})
}

// One email, five concurrent enrolments: one wins, and at least one loser surfaces Fabric's MVCC conflict as Unavailable.
func TestStore_Conflict(t *testing.T) {
	const contenders = 5
	email := fabrictest.Unique("email") + "@" + storetest.RPID

	errs := make([]error, contenders)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range errs {
		p := fabrictest.NewPerson(t)
		user := p.User(t, storetest.Origin, store.NewID(store.UserID), email)
		wg.Go(func() {
			<-start
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			errs[i] = createAccount(ctx, perTopic, user, p.PublicKey)
		})
	}
	close(start)
	wg.Wait()

	var won, conflicted int
	for _, err := range errs {
		switch {
		case err == nil:
			won++
		case store.KindOf(err) == store.Unavailable:
			conflicted++
		case store.KindOf(err) == store.AlreadyExists:
		default:
			t.Errorf("a contender failed with an unexpected error: %v", err)
		}
	}
	if won != 1 {
		t.Errorf("%d contenders won, want exactly 1: %v", won, errs)
	}
	if conflicted == 0 {
		t.Errorf("no contender lost to a commit-time conflict; every loser saw the email already taken: %v", errs)
	}
}

// ListTopicVotes pages through the topic's votes a hundred at a time: a topic
// with exactly one page ends on an empty page, and one more vote on a short
// last page. ListMemberTopics and the member reads take the topic's author
// from the users channel, as a peer does.
func TestStore_TopicReads(t *testing.T) {
	reads := perTopic
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	enrol := func(email string) (fabrictest.Person, string) {
		p := fabrictest.NewPerson(t)
		u := p.User(t, storetest.Origin, store.NewID(store.UserID), fabrictest.Unique(email)+"@"+storetest.RPID)
		if err := createAccount(ctx, perTopic, u, p.PublicKey); err != nil {
			t.Fatalf("enrol: %v", err)
		}
		return p, u.GetId()
	}
	ada, adaID := enrol("ada")
	_, bobID := enrol("bob")

	topicContent := &v1.Topic{Name: "Elections", Description: "voting reform"}
	interp, sig := ada.Sign(t, storetest.Origin, topicContent)
	topic := &v1.TopicSigned{Id: store.NewID(store.TopicID), Recorded: timestamppb.New(fabrictest.SignedAt), AuthorId: adaID, Content: topicContent, Interpretation: interp, UserSignature: sig}
	if err := perTopic.CreateTopic(ctx, adaID, topic); err != nil {
		t.Fatalf("CreateTopic: %v", err)
	}

	vote := func(i int) error {
		propContent := &v1.Prop{TopicId: topic.GetId(), Type: v1.Prop_Statement, Description: fmt.Sprintf("prop %d", i)}
		interp, sig := ada.Sign(t, storetest.Origin, propContent)
		prop := &v1.PropSigned{Id: store.NewID(store.PropID), Recorded: timestamppb.New(fabrictest.SignedAt), AuthorId: adaID, Content: propContent, Interpretation: interp, UserSignature: sig}
		if err := perTopic.CreateProp(ctx, adaID, prop); err != nil {
			return err
		}
		voteContent := &v1.Vote{TopicId: topic.GetId(), PropId: prop.GetId(), UserId: adaID, Position: v1.Vote_For}
		interp, sig = ada.Sign(t, storetest.Origin, voteContent)
		return perTopic.SetVote(ctx, adaID, &v1.VoteSigned{Recorded: timestamppb.New(fabrictest.SignedAt), Content: voteContent, Interpretation: interp, UserSignature: sig})
	}
	addVotes := func(from, to int) {
		var wg sync.WaitGroup
		errs := make([]error, to-from)
		for i := range errs {
			wg.Go(func() { errs[i] = vote(from + i) })
		}
		wg.Wait()
		for _, err := range errs {
			if err != nil {
				t.Fatalf("vote: %v", err)
			}
		}
	}
	check := func(t *testing.T, want int) {
		t.Helper()
		all, err := reads.ListTopicVotes(ctx, topic.GetId(), "")
		if err != nil || len(all) != want {
			t.Fatalf("every vote: got %d (%v), want %d", len(all), err, want)
		}
		mine, err := reads.ListTopicVotes(ctx, topic.GetId(), adaID)
		if err != nil || len(mine) != want {
			t.Fatalf("ada's votes: got %d (%v), want %d", len(mine), err, want)
		}
		none, err := reads.ListTopicVotes(ctx, topic.GetId(), bobID)
		if err != nil || len(none) != 0 {
			t.Fatalf("bob's votes: got %d (%v), want none", len(none), err)
		}
	}

	t.Run("success - a hundred votes fill one page and the next is empty", func(t *testing.T) {
		addVotes(0, 100)
		check(t, 100)
	})
	t.Run("success - a hundred and one votes end on a short page", func(t *testing.T) {
		addVotes(100, 101)
		check(t, 101)
	})
	t.Run("error - a topic with no channel is NotFound", func(t *testing.T) {
		_, err := reads.ListTopicVotes(ctx, store.NewID(store.TopicID), "")
		if store.KindOf(err) != store.NotFound {
			t.Errorf("Kind = %q, want NotFound: %v", store.KindOf(err), err)
		}
	})
	t.Run("success - the author is the topic's member", func(t *testing.T) {
		got, err := reads.ListMembers(ctx, topic.GetId())
		if err != nil || len(got) != 1 || got[0].GetId() != adaID || !proto.Equal(got[0].GetJoined(), topic.GetRecorded()) {
			t.Fatalf("ListMembers: got (%v, %v), want ada joined %v", got, err, topic.GetRecorded())
		}
		if _, err := reads.GetMember(ctx, topic.GetId(), adaID); err != nil {
			t.Errorf("GetMember of the author: %v", err)
		}
		if _, err := reads.GetMember(ctx, topic.GetId(), bobID); store.KindOf(err) != store.NotFound {
			t.Errorf("GetMember of a stranger: Kind = %q, want NotFound: %v", store.KindOf(err), err)
		}
	})
	t.Run("success - ListMemberTopics holds the author's topic, and none for a stranger", func(t *testing.T) {
		got, err := reads.ListMemberTopics(ctx, adaID)
		found := false
		for _, tp := range got {
			found = found || tp.GetId() == topic.GetId()
		}
		if err != nil || !found {
			t.Fatalf("ada: got (%v, %v), want her topic among them", got, err)
		}
		got, err = reads.ListMemberTopics(ctx, bobID)
		if err != nil || len(got) != 0 {
			t.Fatalf("bob: got (%v, %v), want none", got, err)
		}
	})
	t.Run("admission props are held to the users and topics channels", func(t *testing.T) {
		propOf := func(content *v1.Prop) *v1.PropSigned {
			interp, sig := ada.Sign(t, storetest.Origin, content)
			return &v1.PropSigned{Id: store.NewID(store.PropID), Recorded: timestamppb.New(fabrictest.SignedAt), AuthorId: adaID, Content: content, Interpretation: interp, UserSignature: sig}
		}
		for _, tt := range []struct {
			name    string
			content *v1.Prop
			want    store.Kind
		}{
			{"UserAdmit of an enrolled user who is no member", &v1.Prop{TopicId: topic.GetId(), Type: v1.Prop_UserAdmit, Target: &v1.PropTarget{UserId: bobID}}, ""},
			{"UserAdmit of a member", &v1.Prop{TopicId: topic.GetId(), Type: v1.Prop_UserAdmit, Target: &v1.PropTarget{UserId: adaID}}, store.InvalidContent},
			{"UserAdmit of an unenrolled user", &v1.Prop{TopicId: topic.GetId(), Type: v1.Prop_UserAdmit, Target: &v1.PropTarget{UserId: store.NewID(store.UserID)}}, store.InvalidContent},
			{"UserExpulse of a member", &v1.Prop{TopicId: topic.GetId(), Type: v1.Prop_UserExpulse, Target: &v1.PropTarget{UserId: adaID}}, ""},
			{"UserExpulse of a stranger", &v1.Prop{TopicId: topic.GetId(), Type: v1.Prop_UserExpulse, Target: &v1.PropTarget{UserId: bobID}}, store.InvalidContent},
		} {
			if err := perTopic.CreateProp(ctx, adaID, propOf(tt.content)); store.KindOf(err) != tt.want {
				t.Errorf("%s: Kind = %q, want %q: %v", tt.name, store.KindOf(err), tt.want, err)
			}
		}
		other := propOf(&v1.Prop{TopicId: topic.GetId(), Type: v1.Prop_Statement})
		other.AuthorId = bobID
		if err := perTopic.CreateProp(ctx, adaID, other); store.KindOf(err) != store.InvalidContent {
			t.Errorf("author_id of another user: Kind = %q, want InvalidContent: %v", store.KindOf(err), err)
		}
	})
}

// A login resolves the sign-up key and an enrolled key to the same owner on
// the users channel, where the chaincode reads the keys from its own state.
func TestStore_AuthenticateEnrolledKey(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	ada, phone := fabrictest.NewPerson(t), fabrictest.NewPerson(t)
	user := ada.User(t, storetest.Origin, store.NewID(store.UserID), fabrictest.Unique("ada")+"@"+storetest.RPID)
	if err := createAccount(ctx, perTopic, user, ada.PublicKey); err != nil {
		t.Fatalf("enrol: %v", err)
	}
	login := func(who fabrictest.Person) (string, error) {
		challenge := []byte(fabrictest.Unique("challenge"))
		assertion := who.Assert(t, signing.TypeGet, storetest.Origin, challenge, signing.FlagUP|signing.FlagUV)
		return perTopic.Authenticate(ctx, []string{who.KeyID}, challenge, assertion)
	}
	if got, err := login(ada); err != nil || got != user.GetId() {
		t.Fatalf("sign-up key: got (%q, %v), want %q", got, err, user.GetId())
	}

	content := &v1.Key{PublicKey: phone.PublicKey, CredentialId: "credential-of-" + phone.KeyID, UserId: user.GetId()}
	interp, sig := ada.Sign(t, storetest.Origin, content)
	_, possession := phone.Sign(t, storetest.Origin, content)
	record := &v1.KeySigned{Id: store.NewID(store.KeyID), Recorded: timestamppb.New(fabrictest.SignedAt), Content: content, Interpretation: interp, UserSignature: sig}
	if err := perTopic.EnrollKey(ctx, user.GetId(), record, possession); err != nil {
		t.Fatalf("EnrollKey: %v", err)
	}
	if got, err := login(phone); err != nil || got != user.GetId() {
		t.Fatalf("enrolled key: got (%q, %v), want %q", got, err, user.GetId())
	}
}

// createAccount signs record up on s with a passkey credential and user
// handle, as the in-package tests' createAccount does.
func createAccount(ctx context.Context, s any, record *v1.UserSigned, publicKey string) error {
	return s.(interface {
		CreateAccount(ctx context.Context, record *v1.UserSigned, publicKey, credentialID, userHandle string) error
	}).CreateAccount(ctx, record, publicKey, "Y3JlZGVudGlhbA", "aGFuZGxl")
}
