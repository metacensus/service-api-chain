// Package gateway implements store.Store as chaincode invocations over a Fabric gateway, encoded by internal/wire.
package gateway

import (
	"context"
	"fmt"

	"github.com/hyperledger/fabric-gateway/pkg/client"
	"google.golang.org/protobuf/proto"

	v1 "github.com/metacensus/library-api/go/metacensus/v1"
	"github.com/metacensus/library-api/go/store"

	"github.com/metacensus/service-api-chain/internal/channels"
	"github.com/metacensus/service-api-chain/internal/wire"
)

// invoker is the slice of *client.Contract the store calls; tests fake it.
type invoker interface {
	Submit(ctx context.Context, name string, args [][]byte) ([]byte, error)
	Evaluate(ctx context.Context, name string, args [][]byte) ([]byte, error)
}

type contractInvoker struct{ c *client.Contract }

func (i contractInvoker) Submit(ctx context.Context, name string, args [][]byte) ([]byte, error) {
	return i.c.SubmitWithContext(ctx, name, client.WithBytesArguments(args...))
}

func (i contractInvoker) Evaluate(ctx context.Context, name string, args [][]byte) ([]byte, error) {
	return i.c.EvaluateWithContext(ctx, name, client.WithBytesArguments(args...))
}

func newStore(contract func(channel string) invoker, provision channels.Provision) store.Store {
	return &chainStore{contract: contract, provision: provision}
}

type chainStore struct {
	contract  func(channel string) invoker
	provision channels.Provision
}

func (s *chainStore) EnrollUser(ctx context.Context, record *v1.UserSigned, publicKey, passwordHash string) error {
	args, err := wire.EncodeEnrollUser(record, publicKey, passwordHash)
	if err != nil {
		return failure(wire.EnrollUser, err)
	}
	return s.submit(ctx, on(channels.Users), wire.EnrollUser, args)
}

// EnrollKey binds the key on metacensus.users, where the keys live.
func (s *chainStore) EnrollKey(ctx context.Context, callerID string, record *v1.KeySigned, possession *v1.Signature) error {
	args, err := wire.EncodeEnrollKey(callerID, record, possession)
	if err != nil {
		return failure(wire.EnrollKey, err)
	}
	return s.submit(ctx, on(channels.Users), wire.EnrollKey, args)
}

// Authenticate evaluates the login on metacensus.users, where the keys live.
func (s *chainStore) Authenticate(ctx context.Context, keyIDs []string, challenge []byte, assertion *v1.Signature_Assertion) (string, error) {
	args, err := wire.EncodeAuthenticate(keyIDs, challenge, assertion)
	if err != nil {
		return "", failure(wire.Authenticate, err)
	}
	out, err := s.contract(channels.Users).Evaluate(ctx, wire.Authenticate, args)
	if err != nil {
		return "", failure(wire.Authenticate, err)
	}
	return string(out), nil
}

// CreateTopic provisions the topic's channel before the record, so a listed
// topic takes a prop at once (storetest relies on it). A refused record
// strands its channel.
func (s *chainStore) CreateTopic(ctx context.Context, callerID string, record *v1.TopicSigned) error {
	channel, err := channels.Topic(record.GetId())
	if err == nil && s.provision != nil {
		err = s.provision(ctx, channel)
	}
	if err != nil {
		return failure(wire.CreateTopic, err)
	}
	return s.write(ctx, on(channels.Topics), wire.CreateTopic, callerID, record)
}

func (s *chainStore) CreateProp(ctx context.Context, callerID string, record *v1.PropSigned) error {
	return s.write(ctx, onTopic(record.GetContent().GetTopicId()), wire.CreateProp, callerID, record)
}

func (s *chainStore) SetVote(ctx context.Context, callerID string, record *v1.VoteSigned) error {
	return s.write(ctx, onTopic(record.GetContent().GetTopicId()), wire.SetVote, callerID, record)
}

// CreatePublication writes on metacensus.topics, beside the topics that take
// publications up: a publication is global, and no channel kind owns it alone.
func (s *chainStore) CreatePublication(ctx context.Context, record *v1.Publication) error {
	return s.unsigned(ctx, on(channels.Topics), wire.CreatePublication, record)
}

// A publication's versions and files live beside it, on metacensus.topics.

func (s *chainStore) CreatePublicationVersion(ctx context.Context, record *v1.PublicationVersion) error {
	return s.unsigned(ctx, on(channels.Topics), wire.CreatePublicationVersion, record)
}

func (s *chainStore) CreatePublicationFile(ctx context.Context, callerID string, record *v1.PublicationFileSigned) error {
	return s.write(ctx, on(channels.Topics), wire.CreatePublicationFile, callerID, record)
}

func (s *chainStore) CreatePaper(ctx context.Context, callerID string, record *v1.PaperSigned) error {
	return s.write(ctx, onTopic(record.GetContent().GetTopicId()), wire.CreatePaper, callerID, record)
}

func (s *chainStore) Credential(ctx context.Context, email string) (id, passwordHash string, err error) {
	out, err := s.evaluate(ctx, on(channels.Users), wire.Credential, email)
	if err != nil {
		return "", "", err
	}
	items, err := wire.DecodeList(out)
	if err == nil && len(items) != 2 {
		err = fmt.Errorf("credential has %d items, want 2", len(items))
	}
	if err != nil {
		return "", "", failure(wire.Credential, err)
	}
	return string(items[0]), string(items[1]), nil
}

func (s *chainStore) GetUser(ctx context.Context, id string) (*v1.UserSigned, error) {
	return getRecord[*v1.UserSigned](ctx, s, on(channels.Users), wire.GetUser, id)
}

func (s *chainStore) GetTopic(ctx context.Context, id string) (*v1.TopicSigned, error) {
	return getRecord[*v1.TopicSigned](ctx, s, on(channels.Topics), wire.GetTopic, id)
}

// CreateProtocolRegistration and ListProtocolRegistrations are not yet on
// store.Store, so nothing asserts the interface for them.
func (s *chainStore) CreateProtocolRegistration(ctx context.Context, callerID string, record *v1.ProtocolRegistrationSigned) error {
	return s.write(ctx, onTopic(record.GetContent().GetTopicId()), wire.CreateProtocolRegistration, callerID, record)
}

func (s *chainStore) ListProtocolRegistrations(ctx context.Context, topicID, protocolID string) ([]*v1.ProtocolRegistrationSigned, error) {
	return listRecords[*v1.ProtocolRegistrationSigned](ctx, s, onTopic(topicID), wire.ListProtocolRegistrations, topicID, protocolID)
}

func (s *chainStore) GetProp(ctx context.Context, topicID, propID string) (*v1.PropSigned, error) {
	return getRecord[*v1.PropSigned](ctx, s, onTopic(topicID), wire.GetProp, topicID, propID)
}

func (s *chainStore) GetPublication(ctx context.Context, id string) (*v1.Publication, error) {
	return getRecord[*v1.Publication](ctx, s, on(channels.Topics), wire.GetPublication, id)
}

// FindPublicationByIdentifiers returns the publication holding any of ids; an
// identifier with no scheme or no value matches nothing. NotFound if none is
// held.
func (s *chainStore) FindPublicationByIdentifiers(ctx context.Context, ids []*v1.Identifier) (*v1.Publication, error) {
	enc, err := wire.EncodeRecords(ids)
	if err != nil {
		return nil, failure(wire.FindPublicationByIdentifiers, err)
	}
	return getRecord[*v1.Publication](ctx, s, on(channels.Topics), wire.FindPublicationByIdentifiers, string(enc))
}

func (s *chainStore) GetPublicationVersion(ctx context.Context, id string) (*v1.PublicationVersion, error) {
	return getRecord[*v1.PublicationVersion](ctx, s, on(channels.Topics), wire.GetPublicationVersion, id)
}

func (s *chainStore) GetPublicationFile(ctx context.Context, publicationID, fileID string) (*v1.PublicationFileSigned, error) {
	return getRecord[*v1.PublicationFileSigned](ctx, s, on(channels.Topics), wire.GetPublicationFile, publicationID, fileID)
}

func (s *chainStore) GetPaper(ctx context.Context, topicID, paperID string) (*v1.PaperSigned, error) {
	return getRecord[*v1.PaperSigned](ctx, s, onTopic(topicID), wire.GetPaper, topicID, paperID)
}

func (s *chainStore) FindPaper(ctx context.Context, topicID, publicationID string) (*v1.PaperSigned, error) {
	return getRecord[*v1.PaperSigned](ctx, s, onTopic(topicID), wire.FindPaper, topicID, publicationID)
}

func (s *chainStore) ListUsers(ctx context.Context) ([]*v1.UserSigned, error) {
	return listRecords[*v1.UserSigned](ctx, s, on(channels.Users), wire.ListUsers)
}

func (s *chainStore) ListKeys(ctx context.Context, userID string) ([]*v1.KeySigned, error) {
	return listRecords[*v1.KeySigned](ctx, s, on(channels.Users), wire.ListKeys, userID)
}

func (s *chainStore) ListTopics(ctx context.Context) ([]*v1.TopicSigned, error) {
	return listRecords[*v1.TopicSigned](ctx, s, on(channels.Topics), wire.ListTopics)
}

func (s *chainStore) ListProps(ctx context.Context, topicID string) ([]*v1.PropSigned, error) {
	return listRecords[*v1.PropSigned](ctx, s, onTopic(topicID), wire.ListProps, topicID)
}

func (s *chainStore) ListPublicationVersions(ctx context.Context, publicationID string) ([]*v1.PublicationVersion, error) {
	return listRecords[*v1.PublicationVersion](ctx, s, on(channels.Topics), wire.ListPublicationVersions, publicationID)
}

func (s *chainStore) ListPublicationFiles(ctx context.Context, publicationID string) ([]*v1.PublicationFileSigned, error) {
	return listRecords[*v1.PublicationFileSigned](ctx, s, on(channels.Topics), wire.ListPublicationFiles, publicationID)
}

func (s *chainStore) ListPapers(ctx context.Context, topicID string) ([]*v1.PaperSigned, error) {
	return listRecords[*v1.PaperSigned](ctx, s, onTopic(topicID), wire.ListPapers, topicID)
}

func (s *chainStore) ListVotes(ctx context.Context, topicID, propID string) ([]*v1.VoteSigned, error) {
	return listRecords[*v1.VoteSigned](ctx, s, onTopic(topicID), wire.ListVotes, topicID, propID)
}

func (s *chainStore) ListTopicVotes(ctx context.Context, topicID, userID string) ([]*v1.VoteSigned, error) {
	return listRecords[*v1.VoteSigned](ctx, s, onTopic(topicID), wire.ListTopicVotes, topicID, userID)
}

// The member reads run on metacensus.topics: a member is derived from the
// topic's record, which that channel holds.

func (s *chainStore) ListMembers(ctx context.Context, topicID string) ([]*v1.Member, error) {
	return listRecords[*v1.Member](ctx, s, on(channels.Topics), wire.ListMembers, topicID)
}

func (s *chainStore) GetMember(ctx context.Context, topicID, userID string) (*v1.Member, error) {
	return getRecord[*v1.Member](ctx, s, on(channels.Topics), wire.GetMember, topicID, userID)
}

func (s *chainStore) ListMemberTopics(ctx context.Context, userID string) ([]*v1.TopicSigned, error) {
	return listRecords[*v1.TopicSigned](ctx, s, on(channels.Topics), wire.ListMemberTopics, userID)
}

// target is an op's channel. A topic's channel that cannot be resolved or is
// not served answers as the topic not existing: InvalidContent for a write,
// NotFound for a read.
type target struct {
	channel    string
	unresolved error
	topic      bool
}

func on(channel string) target { return target{channel: channel} }

func onTopic(topicID string) target {
	channel, err := channels.Topic(topicID)
	return target{channel: channel, unresolved: err, topic: true}
}

func (s *chainStore) write(ctx context.Context, to target, op, callerID string, record proto.Message) error {
	args, err := wire.EncodeWrite(callerID, record)
	if err != nil {
		return failure(op, err)
	}
	return s.submit(ctx, to, op, args)
}

func (s *chainStore) unsigned(ctx context.Context, to target, op string, record proto.Message) error {
	args, err := wire.EncodeUnsigned(record)
	if err != nil {
		return failure(op, err)
	}
	return s.submit(ctx, to, op, args)
}

func (s *chainStore) submit(ctx context.Context, to target, op string, args [][]byte) error {
	if to.unresolved != nil {
		return store.Errf(store.InvalidContent, op, to.unresolved)
	}
	if _, err := s.contract(to.channel).Submit(ctx, op, args); err != nil {
		return to.failure(store.InvalidContent, op, err)
	}
	return nil
}

func (s *chainStore) evaluate(ctx context.Context, to target, op string, args ...string) ([]byte, error) {
	if to.unresolved != nil {
		return nil, store.Errf(store.NotFound, op, to.unresolved)
	}
	out, err := s.contract(to.channel).Evaluate(ctx, op, wire.EncodeStrings(args...))
	if err != nil {
		return nil, to.failure(store.NotFound, op, err)
	}
	return out, nil
}

func (to target) failure(missing store.Kind, op string, err error) error {
	if to.topic && missingChannel(err) {
		return store.Errf(missing, op, err)
	}
	return failure(op, err)
}

func getRecord[R proto.Message](ctx context.Context, s *chainStore, to target, op string, args ...string) (R, error) {
	var zero R
	out, err := s.evaluate(ctx, to, op, args...)
	if err != nil {
		return zero, err
	}
	rec, err := wire.DecodeRecord[R](out)
	if err != nil {
		return zero, failure(op, err)
	}
	return rec, nil
}

func listRecords[R proto.Message](ctx context.Context, s *chainStore, to target, op string, args ...string) ([]R, error) {
	out, err := s.evaluate(ctx, to, op, args...)
	if err != nil {
		return nil, err
	}
	recs, err := wire.DecodeRecords[R](out)
	if err != nil {
		return nil, failure(op, err)
	}
	return recs, nil
}

func failure(op string, err error) error {
	if kind := classify(err); kind != "" {
		return store.Errf(kind, op, err)
	}
	return fmt.Errorf("%s: %w", op, err)
}

// unsignedPapers is the chain store's unsigned papers, which take no caller.
// Its methods shadow the signed ones on the chain store until store.Store
// drops them; the papers sit on their topic's channel beside the signed ones.
type unsignedPapers struct{ *chainStore }

func (s unsignedPapers) CreatePaper(ctx context.Context, record *v1.Paper) error {
	return s.unsigned(ctx, onTopic(record.GetTopicId()), wire.CreateUnsignedPaper, record)
}

func (s unsignedPapers) GetPaper(ctx context.Context, topicID, paperID string) (*v1.Paper, error) {
	return getRecord[*v1.Paper](ctx, s.chainStore, onTopic(topicID), wire.GetUnsignedPaper, topicID, paperID)
}

func (s unsignedPapers) ListPapers(ctx context.Context, topicID string) ([]*v1.Paper, error) {
	return listRecords[*v1.Paper](ctx, s.chainStore, onTopic(topicID), wire.ListUnsignedPapers, topicID)
}

func (s unsignedPapers) FindPaper(ctx context.Context, topicID, publicationID string) (*v1.Paper, error) {
	return getRecord[*v1.Paper](ctx, s.chainStore, onTopic(topicID), wire.FindUnsignedPaper, topicID, publicationID)
}

// Held to the shape store.Unsigned takes at its next release.
var _ interface {
	CreatePaper(ctx context.Context, record *v1.Paper) error
	GetPaper(ctx context.Context, topicID, paperID string) (*v1.Paper, error)
	ListPapers(ctx context.Context, topicID string) ([]*v1.Paper, error)
	FindPaper(ctx context.Context, topicID, publicationID string) (*v1.Paper, error)
} = unsignedPapers{}
