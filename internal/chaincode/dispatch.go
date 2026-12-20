package chaincode

import (
	"context"
	"fmt"

	"google.golang.org/protobuf/proto"

	"github.com/metacensus/library-api/go/signing"
	"github.com/metacensus/library-api/go/store"

	v1 "github.com/metacensus/library-api/go/metacensus/v1"
	"github.com/metacensus/service-api-chain/internal/ledger"
	"github.com/metacensus/service-api-chain/internal/wire"
)

func Dispatch(kv ledger.KV, registry ledger.Registry, policy signing.Policy, fn string, args [][]byte) ([]byte, error) {
	ctx := context.Background() // the ledger never blocks; there is nothing to cancel
	s := ledger.New(kv, registry, policy)
	switch fn {
	case wire.EnrollUser:
		record, publicKey, hash, err := wire.DecodeEnrollUser(args)
		if err != nil {
			return nil, err
		}
		return nil, s.EnrollUser(ctx, record, publicKey, hash)
	case wire.EnrollKey:
		callerID, record, possession, err := wire.DecodeEnrollKey(args)
		if err != nil {
			return nil, err
		}
		return nil, s.EnrollKey(ctx, callerID, record, possession)
	case wire.Authenticate:
		keyIDs, challenge, assertion, err := wire.DecodeAuthenticate(args)
		if err != nil {
			return nil, err
		}
		userID, err := s.Authenticate(ctx, keyIDs, challenge, assertion)
		return []byte(userID), err
	case wire.CreateTopic:
		return write(ctx, args, &v1.TopicSigned{}, s.CreateTopic)
	case wire.CreateProp:
		return write(ctx, args, &v1.PropSigned{}, s.CreateProp)
	case wire.CreateProtocolRegistration:
		return write(ctx, args, &v1.ProtocolRegistrationSigned{}, s.CreateProtocolRegistration)
	case wire.SetVote:
		return write(ctx, args, &v1.VoteSigned{}, s.SetVote)
	case wire.CreatePublication:
		return unsigned(ctx, args, &v1.Publication{}, s.CreatePublication)
	case wire.CreatePublicationVersion:
		return unsigned(ctx, args, &v1.PublicationVersion{}, s.CreatePublicationVersion)
	case wire.CreatePaper:
		return write(ctx, args, &v1.PaperSigned{}, s.CreatePaper)
	case wire.CreateUnsignedPaper:
		return unsigned(ctx, args, &v1.Paper{}, ledger.NewUnsignedPapers(kv, registry, policy).CreatePaper)
	case wire.CreatePublicationFile:
		return write(ctx, args, &v1.PublicationFileSigned{}, s.CreatePublicationFile)

	case wire.Credential:
		a, err := wire.DecodeStrings(args, 1)
		if err != nil {
			return nil, err
		}
		id, hash, err := s.Credential(ctx, a[0])
		if err != nil {
			return nil, err
		}
		return wire.EncodeList(wire.EncodeStrings(id, hash)), nil
	case wire.GetUser:
		return get(args, 1, func(a []string) (*v1.UserSigned, error) { return s.GetUser(ctx, a[0]) })
	case wire.GetTopic:
		return get(args, 1, func(a []string) (*v1.TopicSigned, error) { return s.GetTopic(ctx, a[0]) })
	case wire.GetProp:
		return get(args, 2, func(a []string) (*v1.PropSigned, error) { return s.GetProp(ctx, a[0], a[1]) })
	case wire.GetPublication:
		return get(args, 1, func(a []string) (*v1.Publication, error) { return s.GetPublication(ctx, a[0]) })
	case wire.FindPublicationByIdentifiers:
		return get(args, 1, func(a []string) (*v1.Publication, error) {
			ids, err := wire.DecodeRecords[*v1.Identifier]([]byte(a[0]))
			if err != nil {
				return nil, err
			}
			return s.FindPublicationByIdentifiers(ctx, ids)
		})
	case wire.GetPaper:
		return get(args, 2, func(a []string) (*v1.PaperSigned, error) { return s.GetPaper(ctx, a[0], a[1]) })
	case wire.FindPaper:
		return get(args, 2, func(a []string) (*v1.PaperSigned, error) { return s.FindPaper(ctx, a[0], a[1]) })
	case wire.GetUnsignedPaper:
		return get(args, 2, func(a []string) (*v1.Paper, error) {
			return ledger.NewUnsignedPapers(kv, registry, policy).GetPaper(ctx, a[0], a[1])
		})
	case wire.FindUnsignedPaper:
		return get(args, 2, func(a []string) (*v1.Paper, error) {
			return ledger.NewUnsignedPapers(kv, registry, policy).FindPaper(ctx, a[0], a[1])
		})
	case wire.GetPublicationVersion:
		return get(args, 1, func(a []string) (*v1.PublicationVersion, error) { return s.GetPublicationVersion(ctx, a[0]) })
	case wire.GetPublicationFile:
		return get(args, 2, func(a []string) (*v1.PublicationFileSigned, error) { return s.GetPublicationFile(ctx, a[0], a[1]) })
	case wire.ListUsers:
		return list(args, 0, func([]string) ([]*v1.UserSigned, error) { return s.ListUsers(ctx) })
	case wire.ListKeys:
		return list(args, 1, func(a []string) ([]*v1.KeySigned, error) { return s.ListKeys(ctx, a[0]) })
	case wire.ListTopics:
		return list(args, 0, func([]string) ([]*v1.TopicSigned, error) { return s.ListTopics(ctx) })
	case wire.ListProps:
		return list(args, 1, func(a []string) ([]*v1.PropSigned, error) { return s.ListProps(ctx, a[0]) })
	case wire.ListPapers:
		return list(args, 1, func(a []string) ([]*v1.PaperSigned, error) { return s.ListPapers(ctx, a[0]) })
	case wire.ListUnsignedPapers:
		return list(args, 1, func(a []string) ([]*v1.Paper, error) {
			return ledger.NewUnsignedPapers(kv, registry, policy).ListPapers(ctx, a[0])
		})
	case wire.ListPublicationVersions:
		return list(args, 1, func(a []string) ([]*v1.PublicationVersion, error) { return s.ListPublicationVersions(ctx, a[0]) })
	case wire.ListPublicationFiles:
		return list(args, 1, func(a []string) ([]*v1.PublicationFileSigned, error) { return s.ListPublicationFiles(ctx, a[0]) })
	case wire.ListProtocolRegistrations:
		return list(args, 2, func(a []string) ([]*v1.ProtocolRegistrationSigned, error) {
			return s.ListProtocolRegistrations(ctx, a[0], a[1])
		})
	case wire.ListVotes:
		return list(args, 2, func(a []string) ([]*v1.VoteSigned, error) { return s.ListVotes(ctx, a[0], a[1]) })
	case wire.ListTopicVotes:
		return list(args, 2, func(a []string) ([]*v1.VoteSigned, error) { return s.ListTopicVotes(ctx, a[0], a[1]) })
	case wire.ListMembers:
		return list(args, 1, func(a []string) ([]*v1.Member, error) { return s.ListMembers(ctx, a[0]) })
	case wire.GetMember:
		return get(args, 2, func(a []string) (*v1.Member, error) { return s.GetMember(ctx, a[0], a[1]) })
	case wire.ListMemberTopics:
		return list(args, 1, func(a []string) ([]*v1.TopicSigned, error) { return s.ListMemberTopics(ctx, a[0]) })

	case wire.GetKey:
		a, err := wire.DecodeStrings(args, 1)
		if err != nil {
			return nil, err
		}
		owner, publicKey, found, err := ledger.Local(kv).Key(a[0])
		if err != nil {
			return nil, fmt.Errorf("%s: %w", fn, err)
		}
		if !found {
			return nil, store.Errf(store.NotFound, fn, nil)
		}
		return wire.EncodeList(wire.EncodeStrings(owner, publicKey)), nil
	}
	return nil, store.Errf(store.InvalidContent, fn, fmt.Errorf("unknown transaction"))
}

func unsigned[R proto.Message](ctx context.Context, args [][]byte, record R, f func(context.Context, R) error) ([]byte, error) {
	if err := wire.DecodeUnsigned(args, record); err != nil {
		return nil, err
	}
	return nil, f(ctx, record)
}

func write[R proto.Message](ctx context.Context, args [][]byte, record R, f func(context.Context, string, R) error) ([]byte, error) {
	callerID, err := wire.DecodeWrite(args, record)
	if err != nil {
		return nil, err
	}
	return nil, f(ctx, callerID, record)
}

func get[R proto.Message](args [][]byte, n int, f func(a []string) (R, error)) ([]byte, error) {
	a, err := wire.DecodeStrings(args, n)
	if err != nil {
		return nil, err
	}
	rec, err := f(a)
	if err != nil {
		return nil, err
	}
	return wire.Record(rec)
}

func list[R proto.Message](args [][]byte, n int, f func(a []string) ([]R, error)) ([]byte, error) {
	a, err := wire.DecodeStrings(args, n)
	if err != nil {
		return nil, err
	}
	recs, err := f(a)
	if err != nil {
		return nil, err
	}
	return wire.EncodeRecords(recs)
}
