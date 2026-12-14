package ledger_test

import (
	"context"
	"strings"
	"testing"

	v1 "github.com/metacensus/library-api/go/metacensus/v1"
	"github.com/metacensus/library-api/go/store"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

// versions is the ledger's slice of store.Unsigned and store.Store for a
// publication's versions and files.
type versions interface {
	CreatePublicationVersion(ctx context.Context, record *v1.PublicationVersion) error
	GetPublicationVersion(ctx context.Context, id string) (*v1.PublicationVersion, error)
	ListPublicationVersions(ctx context.Context, publicationID string) ([]*v1.PublicationVersion, error)
	CreatePublicationFile(ctx context.Context, callerID string, record *v1.PublicationFileSigned) error
	GetPublicationFile(ctx context.Context, publicationID, fileID string) (*v1.PublicationFileSigned, error)
	ListPublicationFiles(ctx context.Context, publicationID string) ([]*v1.PublicationFileSigned, error)
}

// newVersionID mints a version id, of the kind library-api#197 names.
func newVersionID() string {
	return "version:" + strings.SplitN(store.NewID(store.PublicationID), ":", 2)[1]
}

func (w *world) invokeVersions(f func(versions) error) error {
	return w.invoke(func(s store.Store) error { return f(s.(versions)) })
}

func TestLedger_VersionReads(t *testing.T) {
	tests := []struct {
		name string
		read func(s versions) error
		want store.Kind
	}{
		{name: "error - GetPublicationVersion id the world state cannot hold", want: store.NotFound,
			read: func(s versions) error { _, err := s.GetPublicationVersion(ctx, unholdable); return err }},
		{name: "error - ListPublicationVersions publication the world state cannot hold", want: store.NotFound,
			read: func(s versions) error { _, err := s.ListPublicationVersions(ctx, unholdable); return err }},
		{name: "error - ListPublicationFiles publication the world state cannot hold", want: store.NotFound,
			read: func(s versions) error { _, err := s.ListPublicationFiles(ctx, unholdable); return err }},
		{name: "error - GetPublicationFile file the world state cannot hold", want: store.NotFound,
			read: func(s versions) error { _, err := s.GetPublicationFile(ctx, "p", unholdable); return err }},
		{name: "error - GetPublicationFile publication the world state cannot hold", want: store.NotFound,
			read: func(s versions) error { _, err := s.GetPublicationFile(ctx, unholdable, "f"); return err }},
		{name: "error - CreatePublicationVersion publication the world state cannot hold", want: store.InvalidContent,
			read: func(s versions) error {
				return s.CreatePublicationVersion(ctx, &v1.PublicationVersion{Id: newVersionID(), PublicationId: unholdable, Stage: v1.PublicationVersion_Proof})
			}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertKind(t, newWorld(t).invokeVersions(tt.read), tt.want)
		})
	}
}

// A DOI a version holds names no publication: FindPublicationByIdentifiers passes over it.
func TestLedger_FindPublicationByIdentifiersPassesOverAVersion(t *testing.T) {
	w := newWorld(t)
	pub := &v1.Publication{Id: store.NewID(store.PublicationID), Recorded: at, Identifiers: []*v1.Identifier{identifier(v1.Identifier_Pmid, "42")}}
	w.mustUnsigned(func(s store.Unsigned) error { return s.CreatePublication(ctx, pub) })
	version := &v1.PublicationVersion{
		Id:            newVersionID(),
		Recorded:      at,
		PublicationId: pub.GetId(),
		Stage:         v1.PublicationVersion_AuthorsOriginal,
		Identifiers:   []*v1.Identifier{identifier(v1.Identifier_Doi, "10.1/preprint")},
	}
	if err := w.invokeVersions(func(s versions) error { return s.CreatePublicationVersion(ctx, version) }); err != nil {
		t.Fatal(err)
	}
	assertKind(t, w.invokeUnsigned(func(s store.Unsigned) error {
		_, err := s.FindPublicationByIdentifiers(ctx, []*v1.Identifier{identifier(v1.Identifier_Doi, "10.1/preprint")})
		return err
	}), store.NotFound)
	w.mustUnsigned(func(s store.Unsigned) error {
		got, err := s.FindPublicationByIdentifiers(ctx, []*v1.Identifier{identifier(v1.Identifier_Doi, "10.1/preprint"), identifier(v1.Identifier_Pmid, "42")})
		if err == nil && got.GetId() != pub.GetId() {
			t.Errorf("got %s, want %s", got.GetId(), pub.GetId())
		}
		return err
	})
	assertKind(t, w.invokeUnsigned(func(s store.Unsigned) error {
		return s.CreatePublication(ctx, &v1.Publication{Id: store.NewID(store.PublicationID), Identifiers: []*v1.Identifier{identifier(v1.Identifier_Doi, "10.1/preprint")}})
	}), store.AlreadyExists)
}

// A file id is unique across every publication, not only under its own.
func TestLedger_FileIDUniqueAcrossPublications(t *testing.T) {
	w := newWorld(t)
	ada := newPerson(t, "ada")
	w.enroll(ada)
	versionOf := func(pmid string) *v1.PublicationVersion {
		pub := &v1.Publication{Id: store.NewID(store.PublicationID), Recorded: at, Identifiers: []*v1.Identifier{identifier(v1.Identifier_Pmid, pmid)}}
		w.mustUnsigned(func(s store.Unsigned) error { return s.CreatePublication(ctx, pub) })
		version := &v1.PublicationVersion{Id: newVersionID(), Recorded: at, PublicationId: pub.GetId(), Stage: v1.PublicationVersion_VersionOfRecord}
		if err := w.invokeVersions(func(s versions) error { return s.CreatePublicationVersion(ctx, version) }); err != nil {
			t.Fatal(err)
		}
		return version
	}
	fileID := "file:" + strings.SplitN(store.NewID(store.PublicationID), ":", 2)[1]
	fileOf := func(version *v1.PublicationVersion) *v1.PublicationFileSigned {
		content := &v1.PublicationFile{PublicationVersionId: version.GetId(), Sha256: strings.Repeat("a", 64)}
		interp, sig := ada.sign(t, content)
		return &v1.PublicationFileSigned{Id: fileID, Recorded: at, AuthorId: ada.user.GetId(), Content: content, Interpretation: interp, UserSignature: sig}
	}
	caller := ada.user.GetId()
	first, second := versionOf("1"), versionOf("2")
	if err := w.invokeVersions(func(s versions) error { return s.CreatePublicationFile(ctx, caller, fileOf(first)) }); err != nil {
		t.Fatal(err)
	}
	assertKind(t, w.invokeVersions(func(s versions) error { return s.CreatePublicationFile(ctx, caller, fileOf(second)) }), store.AlreadyExists)
	assertKind(t, w.invokeVersions(func(s versions) error {
		_, err := s.GetPublicationFile(ctx, second.GetPublicationId(), fileID)
		return err
	}), store.NotFound)
}

// A file keeps its signed name and its uploader, and a second user's upload
// of the same bytes is refused and leaves the first's name and uploader.
func TestLedger_FileKeepsNameAndUploader(t *testing.T) {
	w := newWorld(t)
	ada, bob := newPerson(t, "ada"), newPerson(t, "bob")
	w.enroll(ada)
	w.enroll(bob)
	pub := &v1.Publication{Id: store.NewID(store.PublicationID), Recorded: at, Identifiers: []*v1.Identifier{identifier(v1.Identifier_Pmid, "1")}}
	w.mustUnsigned(func(s store.Unsigned) error { return s.CreatePublication(ctx, pub) })
	version := &v1.PublicationVersion{Id: newVersionID(), Recorded: at, PublicationId: pub.GetId(), Stage: v1.PublicationVersion_VersionOfRecord}
	if err := w.invokeVersions(func(s versions) error { return s.CreatePublicationVersion(ctx, version) }); err != nil {
		t.Fatal(err)
	}
	fileBy := func(p *person, name string) *v1.PublicationFileSigned {
		content := &v1.PublicationFile{PublicationVersionId: version.GetId(), Sha256: strings.Repeat("a", 64), Name: wrapperspb.String(name)}
		interp, sig := p.sign(t, content)
		return &v1.PublicationFileSigned{Id: store.NewID(store.PublicationFileID), Recorded: at, AuthorId: p.user.GetId(), Content: content, Interpretation: interp, UserSignature: sig}
	}
	first := fileBy(ada, "ada.pdf")
	if err := w.invokeVersions(func(s versions) error { return s.CreatePublicationFile(ctx, ada.user.GetId(), first) }); err != nil {
		t.Fatal(err)
	}
	for name, author := range map[string]string{"not the caller": ada.user.GetId(), "unset": ""} {
		forged := fileBy(bob, "forged.pdf")
		forged.Content.Sha256 = strings.Repeat("b", 64)
		forged.AuthorId = author
		interp, sig := bob.sign(t, forged.Content)
		forged.Interpretation, forged.UserSignature = interp, sig
		t.Run("author_id "+name, func(t *testing.T) {
			assertKind(t, w.invokeVersions(func(s versions) error { return s.CreatePublicationFile(ctx, bob.user.GetId(), forged) }), store.InvalidContent)
		})
	}
	again := fileBy(bob, "bob.pdf")
	assertKind(t, w.invokeVersions(func(s versions) error { return s.CreatePublicationFile(ctx, bob.user.GetId(), again) }), store.AlreadyExists)
	var got *v1.PublicationFileSigned
	if err := w.invokeVersions(func(s versions) (err error) {
		got, err = s.GetPublicationFile(ctx, pub.GetId(), first.GetId())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(got, first) {
		t.Errorf("read back %v, want the first upload %v with its authorId and name", got, first)
	}
	if got.GetAuthorId() != ada.user.GetId() || got.GetContent().GetName().GetValue() != "ada.pdf" {
		t.Errorf("authorId %q and name %q, want Ada's and her file's", got.GetAuthorId(), got.GetContent().GetName().GetValue())
	}
}
