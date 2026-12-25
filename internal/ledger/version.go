package ledger

import (
	"context"
	"slices"
	"strconv"

	v1 "github.com/metacensus/library-api/go/metacensus/v1"
	"github.com/metacensus/library-api/go/store"
)

// A version lives on metacensus.topics beside its publication, keyed under it
// so one scan lists them.
const (
	versionType   = "version"   // (publication, version) → the version
	versionOfType = "versionof" // (version) → heldBy its publication
	stageType     = "stage"     // (publication, stage, published) → heldBy the version
)

// The id kind of a version, as `store.PublicationVersionID` names it; store declares it
// beside the methods below.
const versionKind store.IDKind = "version"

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
