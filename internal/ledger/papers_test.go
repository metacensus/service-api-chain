package ledger_test

import (
	"context"
	"testing"

	v1 "github.com/metacensus/library-api/go/metacensus/v1"
	"github.com/metacensus/library-api/go/store"
	"google.golang.org/protobuf/proto"

	"github.com/metacensus/service-api-chain/internal/ledger"
	"github.com/metacensus/service-api-chain/internal/ledger/memkv"
)

// papers is the ledger's unsigned papers, which store.Unsigned will take.
type papers interface {
	CreatePaper(ctx context.Context, record *v1.Paper) error
	GetPaper(ctx context.Context, topicID, paperID string) (*v1.Paper, error)
	ListPapers(ctx context.Context, topicID string) ([]*v1.Paper, error)
	FindPaper(ctx context.Context, topicID, publicationID string) (*v1.Paper, error)
}

func (w *world) papers(f func(papers) error) error {
	return w.state.Invoke(func(tx *memkv.Tx) error { return f(ledger.NewUnsignedPapers(tx, ledger.Local(tx), policy)) })
}

func TestLedger_UnsignedPapers(t *testing.T) {
	ctx := context.Background()
	ada := newPerson(t, "ada")
	w := newWorld(t)
	w.enroll(ada)
	topicID := store.NewID(store.TopicID)
	w.topic(ada, topicID)
	pubID := store.NewID(store.PublicationID)
	w.mustUnsigned(func(s store.Unsigned) error {
		return s.CreatePublication(ctx, &v1.Publication{Id: pubID, Recorded: at, Identifiers: []*v1.Identifier{identifier(v1.Identifier_Doi, "10.1/p")}})
	})
	paper := &v1.Paper{Id: store.NewID(store.PaperID), TopicId: topicID, PublicationId: pubID, Recorded: at, AuthorId: ada.user.GetId()}
	if err := w.papers(func(p papers) error { return p.CreatePaper(ctx, paper) }); err != nil {
		t.Fatalf("CreatePaper: %v", err)
	}

	t.Run("success - the paper reads back by id, by publication and in its topic's list", func(t *testing.T) {
		err := w.papers(func(p papers) error {
			got, err := p.GetPaper(ctx, topicID, paper.GetId())
			if err != nil || !proto.Equal(got, paper) {
				t.Errorf("GetPaper = (%v, %v), want %v", got, err, paper)
			}
			found, err := p.FindPaper(ctx, topicID, pubID)
			if err != nil || !proto.Equal(found, paper) {
				t.Errorf("FindPaper = (%v, %v), want %v", found, err, paper)
			}
			all, err := p.ListPapers(ctx, topicID)
			if err != nil || len(all) != 1 || !proto.Equal(all[0], paper) {
				t.Errorf("ListPapers = (%v, %v), want [%v]", all, err, paper)
			}
			return nil
		})
		assertKind(t, err, "")
	})
	t.Run("success - a screening prop naming the paper is accepted", func(t *testing.T) {
		prop := ada.propOf(t, store.NewID(store.PropID), &v1.Prop{TopicId: topicID, Type: v1.Prop_PaperScreen, Subject: &v1.PropSubject{PaperId: paper.GetId()}})
		w.must(func(s store.Store) error { return s.CreateProp(ctx, ada.user.GetId(), prop) })
	})
	t.Run("error - a screening prop naming no paper of the topic is InvalidContent", func(t *testing.T) {
		prop := ada.propOf(t, store.NewID(store.PropID), &v1.Prop{TopicId: topicID, Type: v1.Prop_PaperScreen, Subject: &v1.PropSubject{PaperId: store.NewID(store.PaperID)}})
		assertKind(t, w.invoke(func(s store.Store) error { return s.CreateProp(ctx, ada.user.GetId(), prop) }), store.InvalidContent)
	})

	tests := []struct {
		name   string
		record *v1.Paper
		want   store.Kind
	}{
		{"error - the same id twice is AlreadyExists", paper, store.AlreadyExists},
		{"error - the same publication twice in a topic is AlreadyExists", &v1.Paper{Id: store.NewID(store.PaperID), TopicId: topicID, PublicationId: pubID}, store.AlreadyExists},
		{"error - an id that is not a paper id is InvalidContent", &v1.Paper{Id: "p", TopicId: topicID, PublicationId: pubID}, store.InvalidContent},
		{"error - a topic not held is InvalidContent", &v1.Paper{Id: store.NewID(store.PaperID), TopicId: store.NewID(store.TopicID), PublicationId: pubID}, store.InvalidContent},
		{"error - a publication not held is InvalidContent", &v1.Paper{Id: store.NewID(store.PaperID), TopicId: topicID, PublicationId: store.NewID(store.PublicationID)}, store.InvalidContent},
		{"error - no publication is InvalidContent", &v1.Paper{Id: store.NewID(store.PaperID), TopicId: topicID}, store.InvalidContent},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertKind(t, w.papers(func(p papers) error { return p.CreatePaper(ctx, tt.record) }), tt.want)
		})
	}
	t.Run("error - an unknown paper and an unincluded publication are NotFound", func(t *testing.T) {
		_ = w.papers(func(p papers) error {
			_, err := p.GetPaper(ctx, topicID, store.NewID(store.PaperID))
			assertKind(t, err, store.NotFound)
			_, err = p.FindPaper(ctx, topicID, store.NewID(store.PublicationID))
			assertKind(t, err, store.NotFound)
			return nil
		})
	})
}
