package ledger_test

import (
	"context"
	"testing"

	v1 "github.com/metacensus/library-api/go/metacensus/v1"
	"github.com/metacensus/library-api/go/store"
	"google.golang.org/protobuf/proto"

	"github.com/metacensus/service-api-chain/internal/ledger/memkv"
)

// invokeUnsigned runs f against the world as a store.Unsigned.
func (w *world) invokeUnsigned(f func(store.Unsigned) error) error {
	return w.invoke(func(s store.Store) error { return f(s.(store.Unsigned)) })
}

// finder is the ledger's lookup by identifiers, which store.Unsigned does not
// declare yet.
type finder interface {
	FindPublicationByIdentifiers(ctx context.Context, ids []*v1.Identifier) (*v1.Publication, error)
}

func (w *world) invokeFinder(f func(finder) error) error {
	return w.invokeUnsigned(func(s store.Unsigned) error { return f(s.(finder)) })
}

func (w *world) mustFinder(f func(finder) error) {
	w.mustUnsigned(func(s store.Unsigned) error { return f(s.(finder)) })
}

func (w *world) mustUnsigned(f func(store.Unsigned) error) {
	w.t.Helper()
	if err := w.invokeUnsigned(f); err != nil {
		w.t.Fatalf("setup: %v", err)
	}
}

func identifier(s v1.Identifier_Scheme, value string) *v1.Identifier {
	return &v1.Identifier{Scheme: s, Value: value}
}

func TestLedger_PublicationIdentifiers(t *testing.T) {
	newPub := func(ids ...*v1.Identifier) *v1.Publication {
		return &v1.Publication{Id: store.NewID(store.PublicationID), Recorded: at, Identifiers: ids}
	}
	arxiv := identifier(v1.Identifier_Arxiv, "2101.00001")
	held := newPub(identifier(v1.Identifier_Doi, "10.1/held"), arxiv)

	tests := []struct {
		name string
		pub  *v1.Publication
		want store.Kind // the zero Kind: the create succeeds
	}{
		{name: "an identifier of another scheme is held", pub: newPub(identifier(v1.Identifier_Pmcid, "PMC1"))},
		{name: "error - an identifier another publication holds", pub: newPub(arxiv), want: store.AlreadyExists},
		{name: "error - an unspecified scheme", pub: newPub(identifier(v1.Identifier_Unspecified, "x")), want: store.InvalidContent},
		{name: "error - a scheme with no object type", pub: newPub(identifier(v1.Identifier_Scheme(99), "x")), want: store.InvalidContent},
		{name: "error - an empty value", pub: newPub(identifier(v1.Identifier_Isbn, "")), want: store.InvalidContent},
		{name: "error - a value the world state cannot hold", pub: newPub(identifier(v1.Identifier_Handle, unholdable)), want: store.InvalidContent},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t)
			w.mustUnsigned(func(s store.Unsigned) error { return s.CreatePublication(ctx, held) })
			err := w.invokeUnsigned(func(s store.Unsigned) error { return s.CreatePublication(ctx, tt.pub) })
			if tt.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			assertKind(t, err, tt.want)
		})
	}
}

// Each scheme is indexed under its own object type, the persisted key.
func TestLedger_PublicationIdentifierKeys(t *testing.T) {
	w := newWorld(t)
	keys := [][2]string{{"doi", "10.1/a"}, {"pmid", "1"}, {"pmcid", "PMC1"}, {"arxiv", "2101.00001"}, {"isbn", "978-0"}, {"handle", "1/2"}}
	schemes := []v1.Identifier_Scheme{v1.Identifier_Doi, v1.Identifier_Pmid, v1.Identifier_Pmcid, v1.Identifier_Arxiv, v1.Identifier_Isbn, v1.Identifier_Handle}
	pub := &v1.Publication{Id: store.NewID(store.PublicationID), Recorded: at}
	for i, k := range keys {
		pub.Identifiers = append(pub.Identifiers, identifier(schemes[i], k[1]))
	}
	w.mustUnsigned(func(s store.Unsigned) error { return s.CreatePublication(ctx, pub) })
	err := w.state.Invoke(func(tx *memkv.Tx) error {
		for _, k := range keys {
			ik, err := tx.Key(k[0], k[1])
			if err != nil {
				return err
			}
			b, err := tx.Get(ik)
			if err != nil {
				return err
			}
			if string(b) != `{"id":"`+pub.GetId()+`"}` {
				t.Errorf("%s %s: got %s", k[0], k[1], b)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// A publication stored with identifiers and a doi field reads with both.
func TestLedger_PublicationReadsUnion(t *testing.T) {
	w := newWorld(t)
	id := store.NewID(store.PublicationID)
	err := w.state.Invoke(func(tx *memkv.Tx) error {
		pk, err := tx.Key("publication", id)
		if err != nil {
			return err
		}
		return tx.Put(pk, []byte(`{"id":"`+id+`","doi":"10.1/old","identifiers":[{"scheme":"Arxiv","value":"2101.00001"}]}`))
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []*v1.Identifier{identifier(v1.Identifier_Arxiv, "2101.00001"), identifier(v1.Identifier_Doi, "10.1/old")}
	w.mustUnsigned(func(s store.Unsigned) error {
		got, err := s.GetPublication(ctx, id)
		if err != nil {
			return err
		}
		if len(got.GetIdentifiers()) != len(want) || !proto.Equal(got.GetIdentifiers()[0], want[0]) || !proto.Equal(got.GetIdentifiers()[1], want[1]) {
			t.Fatalf("got %v, want identifiers %v", got.GetIdentifiers(), want)
		}
		return nil
	})
}

// A publication stored before identifiers existed holds a doi and a pmid and
// no identifiers: it is found by them and read with them listed.
func TestLedger_PublicationStoredWithoutIdentifiers(t *testing.T) {
	w := newWorld(t)
	id := store.NewID(store.PublicationID)
	err := w.state.Invoke(func(tx *memkv.Tx) error {
		pk, err := tx.Key("publication", id)
		if err != nil {
			return err
		}
		if err := tx.Put(pk, []byte(`{"id":"`+id+`","doi":"10.1/old","pmid":"42"}`)); err != nil {
			return err
		}
		for _, k := range [][2]string{{"doi", "10.1/old"}, {"pmid", "42"}} {
			ik, err := tx.Key(k[0], k[1])
			if err != nil {
				return err
			}
			if err := tx.Put(ik, []byte(`{"id":"`+id+`"}`)); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []*v1.Identifier{identifier(v1.Identifier_Doi, "10.1/old"), identifier(v1.Identifier_Pmid, "42")}
	check := func(t *testing.T, got *v1.Publication) {
		t.Helper()
		if got.GetId() != id || len(got.GetIdentifiers()) != 2 ||
			!proto.Equal(got.GetIdentifiers()[0], want[0]) || !proto.Equal(got.GetIdentifiers()[1], want[1]) {
			t.Fatalf("got %v, want identifiers %v", got, want)
		}
	}
	w.mustUnsigned(func(s store.Unsigned) error {
		got, err := s.GetPublication(ctx, id)
		if err == nil {
			check(t, got)
		}
		return err
	})
	w.mustFinder(func(s finder) error {
		got, err := s.FindPublicationByIdentifiers(ctx, []*v1.Identifier{identifier(v1.Identifier_Unspecified, "x"), identifier(v1.Identifier_Pmid, ""), identifier(v1.Identifier_Pmid, "42")})
		if err == nil {
			check(t, got)
		}
		return err
	})
	assertKind(t, w.invokeUnsigned(func(s store.Unsigned) error {
		return s.CreatePublication(ctx, &v1.Publication{Id: store.NewID(store.PublicationID), Identifiers: []*v1.Identifier{want[0]}})
	}), store.AlreadyExists)
}

func TestLedger_PublicationStoredWithBothShapes(t *testing.T) {
	w := newWorld(t)
	id := store.NewID(store.PublicationID)
	err := w.state.Invoke(func(tx *memkv.Tx) error {
		pk, err := tx.Key("publication", id)
		if err != nil {
			return err
		}
		return tx.Put(pk, []byte(`{"id":"`+id+`","identifiers":[{"scheme":"Doi","value":"10.1/x"}],"doi":"10.1/x","pmid":"42"}`))
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []*v1.Identifier{identifier(v1.Identifier_Doi, "10.1/x"), identifier(v1.Identifier_Pmid, "42")}
	w.mustUnsigned(func(s store.Unsigned) error {
		got, err := s.GetPublication(ctx, id)
		if err != nil {
			return err
		}
		if len(got.GetIdentifiers()) != 2 || !proto.Equal(got.GetIdentifiers()[0], want[0]) || !proto.Equal(got.GetIdentifiers()[1], want[1]) {
			t.Fatalf("identifiers = %v, want %v", got.GetIdentifiers(), want)
		}
		return nil
	})
}
