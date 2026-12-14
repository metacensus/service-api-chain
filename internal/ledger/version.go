package ledger

import (
	"context"
	"slices"
	"strconv"

	v1 "github.com/metacensus/library-api/go/metacensus/v1"
	"github.com/metacensus/library-api/go/store"
)

// A version and a file live on metacensus.topics beside their publication,
// each keyed under the publication so one scan lists them.
const (
	versionType   = "version"   // (publication, version) → the version
	versionOfType = "versionof" // (version) → heldBy its publication
	stageType     = "stage"     // (publication, stage, published) → heldBy the version
	fileType      = "file"      // (publication, file) → the file
	fileOfType    = "fileof"    // (file) → heldBy its publication
	digestType    = "digest"    // (version, sha256) → heldBy the file
)

// The id kinds of a version and a file, as library-api#197 names them; store
// declares them beside the methods below.
const (
	versionKind store.IDKind = "version"
	fileKind    store.IDKind = "file"
)

func (l *ledger) hasPublication(o op, id string) (bool, error) {
	k, err := l.kv.Key(publicationType, id)
	if err != nil {
		return false, nil // an id the world state cannot hold names no publication
	}
	return l.exists(o, k)
}

func (l *ledger) CreatePublicationVersion(_ context.Context, record *v1.PublicationVersion) error {
	const o = op("CreatePublicationVersion")
	if err := validID(o, versionKind, record.GetId()); err != nil {
		return err
	}
	publicationID := record.GetPublicationId()
	found, err := l.hasPublication(o, publicationID)
	if err != nil {
		return err
	}
	if !found || record.GetStage() == v1.PublicationVersion_Unspecified {
		return o.kind(store.InvalidContent, nil)
	}
	k, err := l.key(o, versionType, publicationID, record.GetId())
	if err != nil {
		return err
	}
	of, err := l.key(o, versionOfType, record.GetId())
	if err != nil {
		return err
	}
	stage, err := l.key(o, stageType, publicationID, strconv.Itoa(int(record.GetStage())), record.GetPublished())
	if err != nil {
		return err
	}
	held := []string{of, stage}
	for _, id := range record.GetIdentifiers() {
		ik, err := l.identifierKey(o, id)
		if err != nil {
			return err
		}
		if !slices.Contains(held, ik) {
			held = append(held, ik)
		}
	}
	for _, hk := range append([]string{k}, held...) {
		if err := l.free(o, hk); err != nil {
			return err
		}
	}
	if err := l.put(o, k, record); err != nil {
		return err
	}
	if err := l.put(o, of, heldBy{ID: publicationID}); err != nil {
		return err
	}
	for _, hk := range held[1:] {
		if err := l.put(o, hk, heldBy{ID: record.GetId()}); err != nil {
			return err
		}
	}
	return nil
}

// publicationOf is the publication holding a version, found false for a
// version that does not exist.
func (l *ledger) publicationOf(o op, versionID string) (string, bool, error) {
	return l.heldBy(o, versionOfType, versionID)
}

func (l *ledger) GetPublicationVersion(_ context.Context, id string) (*v1.PublicationVersion, error) {
	const o = op("GetPublicationVersion")
	publicationID, found, err := l.publicationOf(o, id)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, o.kind(store.NotFound, nil)
	}
	return read[*v1.PublicationVersion](l, o, versionType, publicationID, id)
}

func (l *ledger) ListPublicationVersions(_ context.Context, publicationID string) ([]*v1.PublicationVersion, error) {
	const o = op("ListPublicationVersions")
	if err := l.mustPublication(o, publicationID); err != nil {
		return nil, err
	}
	return list[*v1.PublicationVersion](l, o, versionType, publicationID)
}

// mustPublication is NotFound for a publication that does not exist.
func (l *ledger) mustPublication(o op, id string) error {
	found, err := l.hasPublication(o, id)
	if err != nil {
		return err
	}
	if !found {
		return o.kind(store.NotFound, nil)
	}
	return nil
}

func (l *ledger) CreatePublicationFile(_ context.Context, callerID string, record *v1.PublicationFileSigned) error {
	const o = op("CreatePublicationFile")
	c := record.GetContent()
	if err := l.authorize(o, callerID, c, record.GetInterpretation(), record.GetUserSignature()); err != nil {
		return err
	}
	// Any channel member can invoke this under any callerID, so the uploader
	// is held here, not trusted from the service.
	if record.GetAuthorId() != callerID {
		return o.kind(store.InvalidContent, nil)
	}
	if err := validID(o, fileKind, record.GetId()); err != nil {
		return err
	}
	if !lowerHex(c.GetSha256(), 64) {
		return o.kind(store.InvalidContent, nil)
	}
	publicationID, found, err := l.publicationOf(o, c.GetPublicationVersionId())
	if err != nil {
		return err
	}
	if !found {
		return o.kind(store.InvalidContent, nil)
	}
	k, err := l.key(o, fileType, publicationID, record.GetId())
	if err != nil {
		return err
	}
	of, err := l.key(o, fileOfType, record.GetId())
	if err != nil {
		return err
	}
	digest, err := l.key(o, digestType, c.GetPublicationVersionId(), c.GetSha256())
	if err != nil {
		return err
	}
	for _, hk := range []string{k, of, digest} {
		if err := l.free(o, hk); err != nil {
			return err
		}
	}
	if err := l.put(o, k, record); err != nil {
		return err
	}
	if err := l.put(o, of, heldBy{ID: publicationID}); err != nil {
		return err
	}
	return l.put(o, digest, heldBy{ID: record.GetId()})
}

// lowerHex is whether s is n lowercase hex digits.
func lowerHex(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for i := range len(s) {
		if c := s[i]; ('0' > c || c > '9') && ('a' > c || c > 'f') {
			return false
		}
	}
	return true
}

// GetPublicationFile reads an id the world state cannot hold as no file.
func (l *ledger) GetPublicationFile(_ context.Context, publicationID, fileID string) (*v1.PublicationFileSigned, error) {
	const o = op("GetPublicationFile")
	if _, err := l.kv.Key(fileType, publicationID, fileID); err != nil {
		return nil, o.kind(store.NotFound, nil)
	}
	return read[*v1.PublicationFileSigned](l, o, fileType, publicationID, fileID)
}

func (l *ledger) ListPublicationFiles(_ context.Context, publicationID string) ([]*v1.PublicationFileSigned, error) {
	const o = op("ListPublicationFiles")
	if err := l.mustPublication(o, publicationID); err != nil {
		return nil, err
	}
	return list[*v1.PublicationFileSigned](l, o, fileType, publicationID)
}
