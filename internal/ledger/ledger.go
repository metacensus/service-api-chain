// Package ledger is store.Store over Fabric world state. One is built per
// chaincode invocation, whose reads do not see its own writes, so every check
// precedes every Put. Signed records are stored as signing.Canonical bytes
// (protojson's output is not stable across builds) so endorsing
// peers write the same bytes, and nothing here reads a clock, draws
// randomness, or ranges over a map.
package ledger

import (
	"context"
	"crypto/ecdsa"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"slices"
	"strings"
	"time"

	"github.com/metacensus/library-api/go/contract"
	v1 "github.com/metacensus/library-api/go/metacensus/v1"
	"github.com/metacensus/library-api/go/signing"
	"github.com/metacensus/library-api/go/store"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// KV is the world state as one invocation sees it: the seam instead of the
// shim's stub, which is too wide to fake and has no shimtest in
// fabric-chaincode-go/v2.
type KV interface {
	// Get returns nil, nil when the key is absent.
	Get(key string) ([]byte, error)
	Put(key string, value []byte) error
	// Scan returns the values under a partial composite key, in key order.
	Scan(objectType string, attrs ...string) (iter.Seq2[[]byte, error], error)
	// Key fails on an attribute the world state cannot hold.
	Key(objectType string, attrs ...string) (string, error)
}

const (
	userType    = "user"
	emailType   = "email"
	keyType     = "key"
	accountType = "account"
	topicType   = "topic"
	propType    = "prop"
	voteType    = "vote"

	registrationType = "registration"
	registrationOf   = "registrationof"  // (registration) → heldBy its protocol, across every topic
	registrationSig  = "registrationsig" // (topic, challenge) → heldBy the registration

	// enrolledType holds a KeySigned under its owner and id; enrolledByType
	// holds its owner under its id, so an id collides across owners too.
	enrolledType   = "enrolled"
	enrolledByType = "enrolledby"

	// revocationType holds a KeyRevocationSigned under its owner and id;
	// revocationByType holds its owner under its id, as enrolledByType does.
	revocationType   = "revocation"
	revocationByType = "revocationby"

	// authorizationType holds an authorization under its record's Digest.
	authorizationType = "authorization"

	publicationType = "publication"
	paperType       = "paper"
	includesType    = "includes"
)

// heldBy indexes an identifier, under its scheme's object type, to the
// publication or version holding it, a (topic, publication) pair to the
// paper including it, an enrolled key's or a revocation's record id to its
// owner, and a created user's email to the user.
type heldBy struct {
	ID string `json:"id"`
}

// accountRecord is what sign-up keeps of an account's passkey beside its
// user: the sign-up key, the passkey holding it, and the account's user handle.
type accountRecord struct {
	KeyID        string `json:"keyId"`
	CredentialID string `json:"credentialId"`
	UserHandle   string `json:"userHandle"`
}

// Key is a bound key: the account it belongs to, its public key, and the
// recorded of the revocation that ended it, zero while it is live. A revoked
// key signs, logs in and vouches for nothing once its revocation is written,
// whatever the recorded of the write it signs.
type Key struct {
	Owner     string    `json:"owner"`
	PublicKey string    `json:"publicKey"`
	Revoked   time.Time `json:"revoked,omitzero"`
}

func (k Key) live() bool { return k.Revoked.IsZero() }

// authorization is what AuthorizeWrite keeps under a record's Digest: the key
// that authorized the record.
type authorization struct {
	KeyID string `json:"keyId"`
}

// Digest is the hex SHA-256 of signing.Canonical(record), the bytes a signed
// record is stored as, so an authorization under it covers that record alone.
func Digest(record proto.Message) (string, error) {
	b, err := signing.Canonical(record)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// Registry is what metacensus.users and metacensus.topics own, as a write on
// another channel reads it. That read is outside the read set and not
// re-validated at commit, so such a write rests on facts that never change
// once written: a key's binding, an authorization, a topic, a publication,
// and a topic's members while they are its author alone. A key is bound once,
// by sign-up or by EnrollKey, and stays bound when the content of its record
// is removed and when it is revoked. A key's liveness changes, so a write on
// another channel reads it only to refuse early; what holds the write to a
// live key is its authorization, which AuthorizeWrite commits on
// metacensus.users ordered against the key's revocation. A write racing an
// expulsion may pass once passed props admit and expel members; closing that
// race is planned work.
type Registry interface {
	Key(keyID string) (key Key, found bool, err error)
	// Authorization is the key that authorized the record with this Digest;
	// found is false for a record no key authorized.
	Authorization(digest string) (keyID string, found bool, err error)
	HasTopic(topicID string) (bool, error)
	HasPublication(publicationID string) (bool, error)
	HasUser(userID string) (bool, error)
	// Members is ListMembers on metacensus.topics; found is false for a topic
	// it does not hold.
	Members(topicID string) (members []*v1.Member, found bool, err error)
}

func Local(kv KV) Registry { return local{kv} }

type local struct{ kv KV }

func (r local) Key(keyID string) (Key, bool, error) {
	k, err := r.kv.Key(keyType, keyID)
	if err != nil {
		return Key{}, false, nil // a key_id the world state cannot hold names no enrolled key
	}
	b, err := r.kv.Get(k)
	if err != nil || b == nil {
		return Key{}, false, err
	}
	var rec Key
	if err := json.Unmarshal(b, &rec); err != nil {
		return Key{}, false, err
	}
	return rec, true, nil
}

func (r local) Authorization(digest string) (string, bool, error) {
	k, err := r.kv.Key(authorizationType, digest)
	if err != nil {
		return "", false, nil // a digest the world state cannot hold names no authorization
	}
	b, err := r.kv.Get(k)
	if err != nil || b == nil {
		return "", false, err
	}
	var a authorization
	if err := json.Unmarshal(b, &a); err != nil {
		return "", false, err
	}
	return a.KeyID, true, nil
}

func (r local) HasTopic(topicID string) (bool, error) {
	k, err := r.kv.Key(topicType, topicID)
	if err != nil {
		return false, nil // an id the world state cannot hold names no topic
	}
	b, err := r.kv.Get(k)
	return b != nil, err
}

func (r local) HasPublication(publicationID string) (bool, error) {
	k, err := r.kv.Key(publicationType, publicationID)
	if err != nil {
		return false, nil // an id the world state cannot hold names no publication
	}
	b, err := r.kv.Get(k)
	return b != nil, err
}

func (r local) HasUser(userID string) (bool, error) {
	k, err := r.kv.Key(userType, userID)
	if err != nil {
		return false, nil // an id the world state cannot hold names no user
	}
	b, err := r.kv.Get(k)
	return b != nil, err
}

func (r local) Members(topicID string) ([]*v1.Member, bool, error) {
	members, err := New(r.kv, r, signing.Policy{}).ListMembers(context.Background(), topicID)
	if errors.Is(err, store.NotFound) {
		return nil, false, nil
	}
	return members, err == nil, err
}

type ledger struct {
	kv       KV
	registry Registry
	policy   signing.Policy
}

func New(kv KV, registry Registry, policy signing.Policy) *ledger {
	return &ledger{kv: kv, registry: registry, policy: policy}
}

type op string

func (o op) kind(k store.Kind, cause error) error { return store.Errf(k, string(o), cause) }
func (o op) wrap(err error) error                 { return fmt.Errorf("%s: %w", o, err) }

func (l *ledger) key(o op, objectType string, attrs ...string) (string, error) {
	k, err := l.kv.Key(objectType, attrs...)
	if err != nil {
		return "", o.kind(store.InvalidContent, err)
	}
	return k, nil
}

func (l *ledger) get(o op, key string) ([]byte, error) {
	b, err := l.kv.Get(key)
	if err != nil {
		return nil, o.wrap(err)
	}
	return b, nil
}

func decode(b []byte, v any) error {
	if m, ok := v.(proto.Message); ok {
		return contract.Unmarshal(b, m)
	}
	return json.Unmarshal(b, v)
}

func (l *ledger) load(o op, key string, v any) (bool, error) {
	b, err := l.get(o, key)
	if err != nil || b == nil {
		return false, err
	}
	if err := decode(b, v); err != nil {
		return false, o.wrap(err)
	}
	return true, nil
}

func (l *ledger) exists(o op, key string) (bool, error) {
	b, err := l.get(o, key)
	return b != nil, err
}

func (l *ledger) free(o op, key string) error {
	taken, err := l.exists(o, key)
	if err != nil {
		return err
	}
	if taken {
		return o.kind(store.AlreadyExists, nil)
	}
	return nil
}

func (l *ledger) put(o op, key string, v any) error {
	var b []byte
	var err error
	if m, ok := v.(proto.Message); ok {
		b, err = signing.Canonical(m)
	} else {
		b, err = json.Marshal(v)
	}
	if err == nil {
		err = l.kv.Put(key, b)
	}
	if err != nil {
		return o.wrap(err)
	}
	return nil
}

func newOf[M proto.Message]() M {
	var none M
	return none.ProtoReflect().New().Interface().(M)
}

func list[M proto.Message](l *ledger, o op, objectType string, attrs ...string) ([]M, error) {
	return listWhere[M](l, o, nil, objectType, attrs...)
}

func listWhere[M proto.Message](l *ledger, o op, keep func(M) (bool, error), objectType string, attrs ...string) ([]M, error) {
	if _, err := l.key(o, objectType, attrs...); err != nil {
		return nil, err
	}
	seq, err := l.kv.Scan(objectType, attrs...)
	if err != nil {
		return nil, o.wrap(err)
	}
	var out []M
	for b, err := range seq {
		if err != nil {
			return nil, o.wrap(err)
		}
		m := newOf[M]()
		if err := decode(b, m); err != nil {
			return nil, o.wrap(err)
		}
		if keep != nil {
			ok, err := keep(m)
			if err != nil {
				return nil, err
			}
			if !ok {
				continue
			}
		}
		out = append(out, m)
	}
	return out, nil
}

func read[M proto.Message](l *ledger, o op, objectType string, attrs ...string) (M, error) {
	var none M
	k, err := l.key(o, objectType, attrs...)
	if err != nil {
		return none, err
	}
	m := newOf[M]()
	found, err := l.load(o, k, m)
	if err != nil {
		return none, err
	}
	if !found {
		return none, o.kind(store.NotFound, nil)
	}
	return m, nil
}

// validID refuses an id that is not "<kind>:<UUIDv7>". The ledger is where the
// store contract is authoritative, so this is checked here, not in the gateway.
func validID(o op, kind store.IDKind, id string) error {
	if _, err := store.ParseID(kind, id); err != nil {
		return o.kind(store.InvalidContent, err)
	}
	return nil
}

// signed is a record a user signs, whatever its content.
type signed interface {
	proto.Message
	GetInterpretation() *v1.Interpretation
	GetUserSignature() *v1.Signature
	GetRecorded() *timestamppb.Timestamp
}

// authorize holds a write on a channel other than metacensus.users to a live
// key of callerID and to that key's authorization of record, whose content is
// content.
func (l *ledger) authorize(o op, callerID string, record signed, content proto.Message) error {
	sig := record.GetUserSignature()
	if err := l.authorizeBy(l.registry, o, callerID, content, record.GetInterpretation(), sig, record.GetRecorded()); err != nil {
		return err
	}
	digest, err := Digest(record)
	if err != nil {
		return o.wrap(err)
	}
	keyID, found, err := l.registry.Authorization(digest)
	if err != nil {
		return o.wrap(err)
	}
	if !found || keyID != sig.GetKeyId() {
		return o.kind(store.Unauthenticated, nil)
	}
	return nil
}

// authorizeBy is authorize resolving the signing key through keys.
func (l *ledger) authorizeBy(keys Registry, o op, callerID string, content proto.Message, interp *v1.Interpretation, sig *v1.Signature, recorded *timestamppb.Timestamp) error {
	key, found, err := keys.Key(sig.GetKeyId())
	if err != nil {
		return o.wrap(err)
	}
	if !found || key.Owner != callerID || !key.live() {
		return o.kind(store.Unauthenticated, nil)
	}
	pub, err := signing.DecodePublicKey(key.PublicKey)
	if err != nil {
		return o.wrap(err)
	}
	return l.stands(o, pub, content, interp, sig, recorded)
}

// stands holds a user signature: it verifies, then lies within
// store.SignatureWindow of its record's recorded.
func (l *ledger) stands(o op, pub *ecdsa.PublicKey, content proto.Message, interp *v1.Interpretation, sig *v1.Signature, recorded *timestamppb.Timestamp) error {
	if err := l.verifies(o, pub, content, interp, sig); err != nil {
		return err
	}
	if err := store.Timely(sig, recorded); err != nil {
		return o.wrap(err)
	}
	return nil
}

// verifies holds a signature to its key and content alone: a user signature
// through stands, and EnrollKey's possession, which proves the key and not
// when it was made.
func (l *ledger) verifies(o op, pub *ecdsa.PublicKey, content proto.Message, interp *v1.Interpretation, sig *v1.Signature) error {
	if err := signing.VerifyUser(pub, content, interp, sig, l.policy); err != nil {
		return o.kind(store.SignatureInvalid, err)
	}
	return nil
}

// CreateAccount binds the sign-up key as EnrollKey does, and keeps its passkey
// credential and the account's user handle for ListCredentials. An empty
// credential id or user handle is InvalidContent.
func (l *ledger) CreateAccount(_ context.Context, record *v1.UserSigned, publicKey, credentialID, userHandle string) error {
	const o = op("CreateAccount")
	if err := validID(o, store.UserID, record.GetId()); err != nil {
		return err
	}
	if credentialID == "" || userHandle == "" {
		return o.kind(store.InvalidContent, errors.New("credential id and user handle are required"))
	}
	sig := record.GetUserSignature()
	pub, err := signing.EnrolledKey(publicKey, sig.GetKeyId())
	if err != nil {
		return o.kind(store.InvalidContent, err)
	}
	if err := l.stands(o, pub, record.GetContent(), record.GetInterpretation(), sig, record.GetRecorded()); err != nil {
		return err
	}
	emailKey, err := l.key(o, emailType, record.GetContent().GetEmail())
	if err != nil {
		return err
	}
	userKey, err := l.key(o, userType, record.GetId())
	if err != nil {
		return err
	}
	keyKey, err := l.key(o, keyType, sig.GetKeyId())
	if err != nil {
		return err
	}
	accountKey, err := l.key(o, accountType, record.GetId())
	if err != nil {
		return err
	}
	for _, k := range []string{emailKey, userKey, keyKey} {
		if err := l.free(o, k); err != nil {
			return err
		}
	}
	if err := l.put(o, userKey, record); err != nil {
		return err
	}
	if err := l.put(o, emailKey, heldBy{ID: record.GetId()}); err != nil {
		return err
	}
	if err := l.put(o, accountKey, accountRecord{KeyID: sig.GetKeyId(), CredentialID: credentialID, UserHandle: userHandle}); err != nil {
		return err
	}
	return l.put(o, keyKey, Key{Owner: record.GetId(), PublicKey: publicKey})
}

// EnrollKey binds the key of record to callerID's account in the registry
// CreateAccount binds the sign-up key in, so Authenticate and every later write
// resolve it at once, and keeps the record for ListKeys. It runs on
// metacensus.users, so it reads keys from its own world state and not through
// the cross-channel registry.
func (l *ledger) EnrollKey(_ context.Context, callerID string, record *v1.KeySigned, possession *v1.Signature) error {
	const o = op("EnrollKey")
	c, interp := record.GetContent(), record.GetInterpretation()
	if err := l.authorizeBy(Local(l.kv), o, callerID, c, interp, record.GetUserSignature(), record.GetRecorded()); err != nil {
		return err
	}
	if err := validID(o, store.KeyID, record.GetId()); err != nil {
		return err
	}
	pub, err := signing.EnrolledKey(c.GetPublicKey(), possession.GetKeyId())
	if err != nil {
		return o.kind(store.InvalidContent, err)
	}
	if c.GetUserId() != callerID {
		return o.kind(store.InvalidContent, nil)
	}
	if err := l.verifies(o, pub, c, interp, possession); err != nil {
		return err
	}
	keyKey, err := l.key(o, keyType, possession.GetKeyId())
	if err != nil {
		return err
	}
	recordKey, err := l.key(o, enrolledType, callerID, record.GetId())
	if err != nil {
		return err
	}
	byKey, err := l.key(o, enrolledByType, record.GetId())
	if err != nil {
		return err
	}
	for _, k := range []string{keyKey, byKey} {
		if err := l.free(o, k); err != nil {
			return err
		}
	}
	if err := l.put(o, recordKey, record); err != nil {
		return err
	}
	if err := l.put(o, byKey, heldBy{ID: callerID}); err != nil {
		return err
	}
	return l.put(o, keyKey, Key{Owner: callerID, PublicKey: c.GetPublicKey()})
}

// ListKeys returns the keys userID enrolled through EnrollKey, oldest first.
func (l *ledger) ListKeys(_ context.Context, userID string) ([]*v1.KeySigned, error) {
	const o = op("ListKeys")
	if userID == "" {
		return nil, nil
	}
	keys, err := list[*v1.KeySigned](l, o, enrolledType, userID)
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(keys, func(a, b *v1.KeySigned) int {
		return a.GetRecorded().AsTime().Compare(b.GetRecorded().AsTime())
	})
	return keys, nil
}

// ListCredentials returns the sign-up key's credential, then each enrolled
// key's in ListKeys' order, with the user handle CreateAccount kept. A revoked
// key is left out, the sign-up key included.
func (l *ledger) ListCredentials(ctx context.Context, userID string) (*v1.CredentialList, error) {
	const o = op("ListCredentials")
	accountKey, err := l.kv.Key(accountType, userID)
	if err != nil {
		return nil, o.kind(store.NotFound, err) // an id the world state cannot hold names no user
	}
	var a accountRecord
	found, err := l.load(o, accountKey, &a)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, o.kind(store.NotFound, nil)
	}
	keys, err := l.ListKeys(ctx, userID)
	if err != nil {
		return nil, err
	}
	registry := Local(l.kv)
	live := func(keyID string) (bool, error) {
		key, found, err := registry.Key(keyID)
		if err != nil {
			return false, o.wrap(err)
		}
		return found && key.live(), nil
	}
	out := &v1.CredentialList{UserHandle: a.UserHandle}
	if ok, err := live(a.KeyID); err != nil {
		return nil, err
	} else if ok {
		out.Items = append(out.Items, &v1.Credential{CredentialId: a.CredentialID, KeyId: a.KeyID})
	}
	for _, k := range keys {
		pub, err := signing.DecodePublicKey(k.GetContent().GetPublicKey())
		if err != nil {
			return nil, o.wrap(err)
		}
		keyID, err := signing.KeyID(pub)
		if err != nil {
			return nil, o.wrap(err)
		}
		if ok, err := live(keyID); err != nil {
			return nil, err
		} else if ok {
			out.Items = append(out.Items, &v1.Credential{CredentialId: k.GetContent().GetCredentialId(), KeyId: keyID})
		}
	}
	return out, nil
}

// Authenticate returns the owner of the first of keyIDs that is enrolled,
// when that key is live and assertion stands as a login under challenge. It
// writes nothing. No enrolled key, a revoked one and an assertion that fails
// answer with the same Kind, Unauthenticated; the cause stays in logs. It
// runs on metacensus.users, so it reads keys from its own world state and not
// through the cross-channel registry.
func (l *ledger) Authenticate(_ context.Context, keyIDs []string, challenge []byte, assertion *v1.Signature_Assertion) (string, error) {
	const o = op("Authenticate")
	keys := Local(l.kv)
	for _, keyID := range keyIDs {
		key, found, err := keys.Key(keyID)
		if err != nil {
			return "", o.wrap(err)
		}
		if !found {
			continue
		}
		if !key.live() {
			return "", o.kind(store.Unauthenticated, fmt.Errorf("key %s is revoked", keyID))
		}
		pub, err := signing.DecodePublicKey(key.PublicKey)
		if err != nil {
			return "", o.wrap(err)
		}
		if err := signing.VerifyAssertion(pub, assertion, challenge, l.policy); err != nil {
			return "", o.kind(store.Unauthenticated, err)
		}
		return key.Owner, nil
	}
	return "", o.kind(store.Unauthenticated, nil)
}

// CreateKeyRevocation ends keys of callerID's account: each named key's
// binding takes the revocation's recorded as Key.Revoked, and stays bound. It
// runs on metacensus.users with the keys, so its checks read what its writes
// replace, in one transaction.
func (l *ledger) CreateKeyRevocation(_ context.Context, callerID string, record *v1.KeyRevocationSigned) error {
	const o = op("CreateKeyRevocation")
	c := record.GetContent()
	keys := Local(l.kv)
	if err := l.authorizeBy(keys, o, callerID, c, record.GetInterpretation(), record.GetUserSignature(), record.GetRecorded()); err != nil {
		return err
	}
	if err := validID(o, store.KeyRevocationID, record.GetId()); err != nil {
		return err
	}
	// Key.Revoked's zero is a live key, so no revocation is recorded at it.
	if record.GetRecorded().AsTime().IsZero() {
		return o.kind(store.InvalidContent, errors.New("recorded is the zero time"))
	}
	named := c.GetKeyIds()
	if len(named) == 0 || c.GetUserId() != callerID {
		return o.kind(store.InvalidContent, nil)
	}
	bound := make([]Key, len(named))
	for i, keyID := range named {
		key, found, err := keys.Key(keyID)
		if err != nil {
			return o.wrap(err)
		}
		if slices.Contains(named[:i], keyID) || !found || key.Owner != callerID {
			return o.kind(store.InvalidContent, nil)
		}
		bound[i] = key
	}
	live, err := l.liveKeys(o, callerID)
	if err != nil {
		return err
	}
	kept := slices.DeleteFunc(live, func(keyID string) bool { return slices.Contains(named, keyID) })
	if len(kept) < keptLiveKeys {
		return o.kind(store.InvalidContent, fmt.Errorf("the revocation would leave the account %d live keys, fewer than %d", len(kept), keptLiveKeys))
	}
	if slices.ContainsFunc(bound, func(k Key) bool { return !k.live() }) {
		return o.kind(store.AlreadyExists, errors.New("a named key is already revoked"))
	}
	recordKey, err := l.key(o, revocationType, callerID, record.GetId())
	if err != nil {
		return err
	}
	byKey, err := l.key(o, revocationByType, record.GetId())
	if err != nil {
		return err
	}
	if err := l.free(o, byKey); err != nil {
		return err
	}
	if err := l.put(o, recordKey, record); err != nil {
		return err
	}
	if err := l.put(o, byKey, heldBy{ID: callerID}); err != nil {
		return err
	}
	revoked := record.GetRecorded().AsTime().UTC()
	for i, keyID := range named {
		keyKey, err := l.key(o, keyType, keyID)
		if err != nil {
			return err
		}
		bound[i].Revoked = revoked
		if err := l.put(o, keyKey, bound[i]); err != nil {
			return err
		}
	}
	return nil
}

// AuthorizeWrite records that keyID, bound to callerID and live, authorizes
// the record whose Digest is digest, as a write on another channel requires.
// It runs on metacensus.users and reads the key in its own transaction, so a
// revocation that commits after its endorsement fails its commit with
// MVCC_READ_CONFLICT. It reads nothing it writes: a retry of the same record
// puts the same value again, and only the key's record conflicts with it.
func (l *ledger) AuthorizeWrite(_ context.Context, callerID, keyID, digest string) error {
	const o = op("AuthorizeWrite")
	key, found, err := Local(l.kv).Key(keyID)
	if err != nil {
		return o.wrap(err)
	}
	if !found || key.Owner != callerID || !key.live() {
		return o.kind(store.Unauthenticated, nil)
	}
	if !lowerHex(digest, 64) {
		return o.kind(store.InvalidContent, nil)
	}
	k, err := l.key(o, authorizationType, digest)
	if err != nil {
		return err
	}
	return l.put(o, k, authorization{KeyID: keyID})
}

// keptLiveKeys is how many live keys an account keeps through a revocation.
const keptLiveKeys = 2

// liveKeys is the key ids of userID's account that are not revoked: its
// sign-up key, then each key it enrolled.
func (l *ledger) liveKeys(o op, userID string) ([]string, error) {
	user, err := read[*v1.UserSigned](l, o, userType, userID)
	if err != nil {
		return nil, err
	}
	ids := []string{user.GetUserSignature().GetKeyId()}
	enrolled, err := list[*v1.KeySigned](l, o, enrolledType, userID)
	if err != nil {
		return nil, err
	}
	for _, k := range enrolled {
		pub, err := signing.DecodePublicKey(k.GetContent().GetPublicKey())
		if err != nil {
			return nil, o.wrap(err)
		}
		id, err := signing.KeyID(pub)
		if err != nil {
			return nil, o.wrap(err)
		}
		ids = append(ids, id)
	}
	keys := Local(l.kv)
	var live []string
	for _, id := range ids {
		key, found, err := keys.Key(id)
		if err != nil {
			return nil, o.wrap(err)
		}
		if found && key.live() {
			live = append(live, id)
		}
	}
	return live, nil
}

// ListKeyRevocations returns userID's revocations, oldest first.
func (l *ledger) ListKeyRevocations(_ context.Context, userID string) ([]*v1.KeyRevocationSigned, error) {
	const o = op("ListKeyRevocations")
	if userID == "" {
		return nil, nil
	}
	revocations, err := list[*v1.KeyRevocationSigned](l, o, revocationType, userID)
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(revocations, func(a, b *v1.KeyRevocationSigned) int {
		return a.GetRecorded().AsTime().Compare(b.GetRecorded().AsTime())
	})
	return revocations, nil
}

func (l *ledger) GetUser(_ context.Context, id string) (*v1.UserSigned, error) {
	return read[*v1.UserSigned](l, "GetUser", userType, id)
}

func (l *ledger) ListUsers(_ context.Context) ([]*v1.UserSigned, error) {
	return list[*v1.UserSigned](l, "ListUsers", userType)
}

func (l *ledger) CreateTopic(_ context.Context, callerID string, record *v1.TopicSigned) error {
	const o = op("CreateTopic")
	if err := l.authorize(o, callerID, record, record.GetContent()); err != nil {
		return err
	}
	if err := validID(o, store.TopicID, record.GetId()); err != nil {
		return err
	}
	// As CreateProp: any channel member can invoke this under any callerID.
	if record.GetAuthorId() != callerID {
		return o.kind(store.InvalidContent, nil)
	}
	k, err := l.key(o, topicType, record.GetId())
	if err != nil {
		return err
	}
	if err := l.free(o, k); err != nil {
		return err
	}
	return l.put(o, k, record)
}

func (l *ledger) GetTopic(_ context.Context, id string) (*v1.TopicSigned, error) {
	return read[*v1.TopicSigned](l, "GetTopic", topicType, id)
}

func (l *ledger) ListTopics(_ context.Context) ([]*v1.TopicSigned, error) {
	return list[*v1.TopicSigned](l, "ListTopics", topicType)
}

func (l *ledger) CreateProp(_ context.Context, callerID string, record *v1.PropSigned) error {
	const o = op("CreateProp")
	if err := l.authorize(o, callerID, record, record.GetContent()); err != nil {
		return err
	}
	if err := validID(o, store.PropID, record.GetId()); err != nil {
		return err
	}
	topicID := record.GetContent().GetTopicId()
	hasTopic, err := l.registry.HasTopic(topicID)
	if err != nil {
		return o.wrap(err)
	}
	if !hasTopic {
		return o.kind(store.InvalidContent, nil)
	}
	// Any channel member can invoke this under any callerID, so the record's
	// author and target are held here, not trusted from the service.
	if record.GetAuthorId() != callerID {
		return o.kind(store.InvalidContent, nil)
	}
	if err := l.admission(o, record.GetContent()); err != nil {
		return err
	}
	if err := l.subject(o, record.GetContent()); err != nil {
		return err
	}
	k, err := l.key(o, propType, topicID, record.GetId())
	if err != nil {
		return err
	}
	if err := l.free(o, k); err != nil {
		return err
	}
	return l.put(o, k, record)
}

// admission holds a prop's target to its type: a UserAdmit names an enrolled
// user who is not yet a member, a UserExpulse a current member, and no other
// type names anyone.
func (l *ledger) admission(o op, c *v1.Prop) error {
	t := c.GetType()
	if t != v1.Prop_UserAdmit && t != v1.Prop_UserExpulse {
		if c.GetTarget() != nil {
			return o.kind(store.InvalidContent, nil)
		}
		return nil
	}
	userID := c.GetTarget().GetUserId()
	if userID == "" {
		return o.kind(store.InvalidContent, nil)
	}
	if t == v1.Prop_UserAdmit {
		enrolled, err := l.registry.HasUser(userID)
		if err != nil {
			return o.wrap(err)
		}
		if !enrolled {
			return o.kind(store.InvalidContent, nil)
		}
	}
	members, found, err := l.registry.Members(c.GetTopicId())
	if err != nil {
		return o.wrap(err)
	}
	if !found {
		return o.kind(store.InvalidContent, nil)
	}
	isMember := slices.ContainsFunc(members, func(m *v1.Member) bool { return m.GetId() == userID })
	if isMember != (t == v1.Prop_UserExpulse) {
		return o.kind(store.InvalidContent, nil)
	}
	return nil
}

// subject holds a prop's subject to its type: a PaperScreen, PaperEligible,
// PaperExtractionComplete or PaperIncludeMetaAnalysis names a paper held under
// its topic, and no other type names any.
func (l *ledger) subject(o op, c *v1.Prop) error {
	switch c.GetType() {
	case v1.Prop_PaperScreen, v1.Prop_PaperEligible, v1.Prop_PaperExtractionComplete, v1.Prop_PaperIncludeMetaAnalysis:
		paperID := c.GetSubject().GetPaperId()
		if paperID == "" {
			return o.kind(store.InvalidContent, nil)
		}
		k, err := l.key(o, paperType, c.GetTopicId(), paperID)
		if err != nil {
			return err
		}
		held, err := l.exists(o, k)
		if err != nil {
			return err
		}
		if !held {
			return o.kind(store.InvalidContent, nil)
		}
	default:
		if c.GetSubject() != nil {
			return o.kind(store.InvalidContent, nil)
		}
	}
	return nil
}

func (l *ledger) GetProp(_ context.Context, topicID, propID string) (*v1.PropSigned, error) {
	return read[*v1.PropSigned](l, "GetProp", propType, topicID, propID)
}

func (l *ledger) ListProps(_ context.Context, topicID string) ([]*v1.PropSigned, error) {
	return list[*v1.PropSigned](l, "ListProps", propType, topicID)
}

// CreateProtocolRegistration holds the registration to its topic and its
// author, and keeps it under (topic, protocol, id), its id once across every
// topic, and its signed statement once per topic. Drafts are not on the
// ledger, so nothing here checks that the protocol exists or that the digest
// is its draft's: the layer above checks both.
func (l *ledger) CreateProtocolRegistration(_ context.Context, callerID string, record *v1.ProtocolRegistrationSigned) error {
	const o = op("CreateProtocolRegistration")
	if err := l.authorize(o, callerID, record, record.GetContent()); err != nil {
		return err
	}
	if err := validID(o, store.ProtocolRegistrationID, record.GetId()); err != nil {
		return err
	}
	c := record.GetContent()
	if err := validID(o, store.ProtocolID, c.GetProtocolId()); err != nil {
		return err
	}
	// Any channel member can invoke this under any callerID, so the record's
	// author is held here, not trusted from the service.
	if record.GetAuthorId() != callerID {
		return o.kind(store.InvalidContent, nil)
	}
	members, found, err := l.registry.Members(c.GetTopicId())
	if err != nil {
		return o.wrap(err)
	}
	if !found || !slices.ContainsFunc(members, func(m *v1.Member) bool { return m.GetId() == callerID }) {
		return o.kind(store.InvalidContent, nil)
	}
	digest, ok := strings.CutPrefix(c.GetProtocolSha256(), "sha256:")
	if !ok || !lowerHex(digest, 64) {
		return o.kind(store.InvalidContent, nil)
	}
	k, err := l.key(o, registrationType, c.GetTopicId(), c.GetProtocolId(), record.GetId())
	if err != nil {
		return err
	}
	// A registration's id is held across every topic and protocol.
	of, err := l.key(o, registrationOf, record.GetId())
	if err != nil {
		return err
	}
	// One registration per signature: the list's order is its ids', which no
	// signature covers, so a replay under a fresh id would make an older draft
	// stand again. The challenge is what the signature covers, so no
	// re-encoding or re-assertion of the same signed statement gets past it.
	sig := record.GetUserSignature()
	challenge, err := signing.UserChallenge(c, record.GetInterpretation(), sig.GetKeyId(), sig.GetTime())
	if err != nil {
		return o.wrap(err)
	}
	signed, err := l.key(o, registrationSig, c.GetTopicId(), hex.EncodeToString(challenge))
	if err != nil {
		return err
	}
	for _, hk := range []string{k, of, signed} {
		if err := l.free(o, hk); err != nil {
			return err
		}
	}
	if err := l.put(o, k, record); err != nil {
		return err
	}
	if err := l.put(o, of, heldBy{ID: c.GetProtocolId()}); err != nil {
		return err
	}
	return l.put(o, signed, heldBy{ID: record.GetId()})
}

// ListProtocolRegistrations returns a protocol's registrations oldest first:
// their ids are UUIDv7, so key order is minting order. The key's attributes end
// in a separator, so one protocol's prefix never reaches another's.
func (l *ledger) ListProtocolRegistrations(_ context.Context, topicID, protocolID string) ([]*v1.ProtocolRegistrationSigned, error) {
	return list[*v1.ProtocolRegistrationSigned](l, "ListProtocolRegistrations", registrationType, topicID, protocolID)
}

func (l *ledger) SetVote(_ context.Context, callerID string, record *v1.VoteSigned) error {
	const o = op("SetVote")
	c := record.GetContent()
	if err := l.authorize(o, callerID, record, c); err != nil {
		return err
	}
	if c.GetUserId() == "" || c.GetUserId() != callerID {
		return o.kind(store.InvalidContent, nil)
	}
	propKey, err := l.key(o, propType, c.GetTopicId(), c.GetPropId())
	if err != nil {
		return err
	}
	hasProp, err := l.exists(o, propKey)
	if err != nil {
		return err
	}
	if !hasProp {
		return o.kind(store.InvalidContent, nil)
	}
	k, err := l.key(o, voteType, c.GetTopicId(), c.GetPropId(), c.GetUserId())
	if err != nil {
		return err
	}
	standing := &v1.VoteSigned{}
	found, err := l.load(o, k, standing)
	if err != nil {
		return err
	}
	if found && standing.GetRemoval() != nil {
		return o.kind(store.AlreadyExists, nil)
	}
	return l.put(o, k, record)
}

func (l *ledger) ListVotes(_ context.Context, topicID, propID string) ([]*v1.VoteSigned, error) {
	return list[*v1.VoteSigned](l, "ListVotes", voteType, topicID, propID)
}

// ListTopicVotes returns every vote in the topic, or only userID's when it is set.
func (l *ledger) ListTopicVotes(_ context.Context, topicID, userID string) ([]*v1.VoteSigned, error) {
	const o = op("ListTopicVotes")
	// A channel can outlive a failed CreateTopic.
	exists, err := l.registry.HasTopic(topicID)
	if err != nil {
		return nil, o.wrap(err)
	}
	if !exists {
		return nil, o.kind(store.NotFound, nil)
	}
	// Vote keys put the prop before the voter, so only the topic is a prefix.
	return listWhere(l, o, func(v *v1.VoteSigned) (bool, error) {
		return userID == "" || v.GetContent().GetUserId() == userID, nil
	}, voteType, topicID)
}

// owner is who a key id belongs to; found is false for a key no user owns.
func (l *ledger) owner(o op, keyID string) (owner string, found bool, err error) {
	key, found, err := l.registry.Key(keyID)
	if err != nil {
		return "", false, o.wrap(err)
	}
	return key.Owner, found, nil
}

// founder is the owner of the topic's signing key; a topic whose key no user
// owns is an error to the reads of one topic.
func (l *ledger) founder(o op, topic *v1.TopicSigned) (string, error) {
	keyID := topic.GetUserSignature().GetKeyId()
	owner, found, err := l.owner(o, keyID)
	if err != nil {
		return "", err
	}
	if !found {
		return "", o.wrap(fmt.Errorf("topic %s is signed by key %q, which no user owns", topic.GetId(), keyID))
	}
	return owner, nil
}

// ListMembers is the topic's members: its author, joined when the topic was
// recorded. Passed UserAdmit and UserExpulse props will add and remove members
// once https://github.com/metacensus/library-api/issues/132 decides when a prop passes.
func (l *ledger) ListMembers(_ context.Context, topicID string) ([]*v1.Member, error) {
	const o = op("ListMembers")
	topic, err := read[*v1.TopicSigned](l, o, topicType, topicID)
	if err != nil {
		return nil, err
	}
	founder, err := l.founder(o, topic)
	if err != nil {
		return nil, err
	}
	return []*v1.Member{{Id: founder, Joined: topic.GetRecorded()}}, nil
}

func (l *ledger) GetMember(ctx context.Context, topicID, userID string) (*v1.Member, error) {
	const o = op("GetMember")
	members, err := l.ListMembers(ctx, topicID)
	if err != nil {
		return nil, err
	}
	for _, m := range members {
		if m.GetId() == userID {
			return m, nil
		}
	}
	return nil, o.kind(store.NotFound, nil)
}

// ListMemberTopics reads every topic record and resolves each one's key, so it
// costs one registry lookup per distinct key: linear in the topics on
// metacensus.topics. A topic whose key no user owns has no members and is
// skipped.
func (l *ledger) ListMemberTopics(_ context.Context, userID string) ([]*v1.TopicSigned, error) {
	const o = op("ListMemberTopics")
	if userID == "" {
		return nil, nil
	}
	type resolved struct {
		owner string
		found bool
	}
	owners := map[string]resolved{}
	return listWhere(l, o, func(t *v1.TopicSigned) (bool, error) {
		keyID := t.GetUserSignature().GetKeyId()
		r, ok := owners[keyID]
		if !ok {
			var err error
			if r.owner, r.found, err = l.owner(o, keyID); err != nil {
				return false, err
			}
			owners[keyID] = r
		}
		return r.found && r.owner == userID, nil
	}, topicType)
}

// union is ids with a doi and a pmid read from a stored record, each once.
func union(ids []*v1.Identifier, doi, pmid string) []*v1.Identifier {
	var out []*v1.Identifier
	add := func(id *v1.Identifier) {
		if !slices.ContainsFunc(out, func(h *v1.Identifier) bool { return proto.Equal(h, id) }) {
			out = append(out, id)
		}
	}
	for _, id := range ids {
		add(id)
	}
	if doi != "" {
		add(&v1.Identifier{Scheme: v1.Identifier_Doi, Value: doi})
	}
	if pmid != "" {
		add(&v1.Identifier{Scheme: v1.Identifier_Pmid, Value: pmid})
	}
	return out
}

// schemeTypes is the object type each identifier scheme is indexed under:
// persisted keys, so written here rather than derived from the enum's names.
var schemeTypes = map[v1.Identifier_Scheme]string{
	v1.Identifier_Doi:    "doi",
	v1.Identifier_Pmid:   "pmid",
	v1.Identifier_Pmcid:  "pmcid",
	v1.Identifier_Arxiv:  "arxiv",
	v1.Identifier_Isbn:   "isbn",
	v1.Identifier_Handle: "handle",
}

// identifierKey is the index key of an identifier; a scheme schemeTypes does
// not name has none.
func (l *ledger) identifierKey(o op, id *v1.Identifier) (string, error) {
	objectType, ok := schemeTypes[id.GetScheme()]
	if !ok || id.GetValue() == "" {
		return "", o.kind(store.InvalidContent, nil)
	}
	return l.key(o, objectType, id.GetValue())
}

func (l *ledger) CreatePublication(_ context.Context, record *v1.Publication) error {
	const o = op("CreatePublication")
	if err := validID(o, store.PublicationID, record.GetId()); err != nil {
		return err
	}
	ids := record.GetIdentifiers()
	if len(ids) == 0 {
		return o.kind(store.InvalidContent, nil)
	}
	k, err := l.key(o, publicationType, record.GetId())
	if err != nil {
		return err
	}
	held := []string{k}
	for _, id := range ids {
		ik, err := l.identifierKey(o, id)
		if err != nil {
			return err
		}
		if !slices.Contains(held, ik) {
			held = append(held, ik)
		}
	}
	for _, hk := range held {
		if err := l.free(o, hk); err != nil {
			return err
		}
	}
	if err := l.put(o, k, record); err != nil {
		return err
	}
	for _, hk := range held[1:] {
		if err := l.put(o, hk, heldBy{ID: record.GetId()}); err != nil {
			return err
		}
	}
	return nil
}

func (l *ledger) GetPublication(_ context.Context, id string) (*v1.Publication, error) {
	const o = op("GetPublication")
	k, err := l.key(o, publicationType, id)
	if err != nil {
		return nil, err
	}
	b, err := l.get(o, k)
	if err != nil {
		return nil, err
	}
	if b == nil {
		return nil, o.kind(store.NotFound, nil)
	}
	pub, err := decodePublication(b)
	if err != nil {
		return nil, o.wrap(err)
	}
	return pub, nil
}

// decodePublication reads a stored publication. The ledger is permanent, so a
// stored record may carry the doi and pmid keys Publication has no fields for:
// they are read into its identifiers, which the ledger indexes them by.
func decodePublication(b []byte) (*v1.Publication, error) {
	var raw struct{ Doi, Pmid string }
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, err
	}
	pub := &v1.Publication{}
	// Publication has no doi or pmid field; DiscardUnknown is for those keys.
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(b, pub); err != nil {
		return nil, err
	}
	pub.Identifiers = union(pub.GetIdentifiers(), raw.Doi, raw.Pmid)
	return pub, nil
}

// FindPublicationByIdentifiers returns the publication holding the first of
// ids any publication holds; an identifier with no scheme or no value matches
// nothing. NotFound if none is held.
func (l *ledger) FindPublicationByIdentifiers(ctx context.Context, ids []*v1.Identifier) (*v1.Publication, error) {
	const o = op("FindPublicationByIdentifiers")
	for _, id := range ids {
		objectType, ok := schemeTypes[id.GetScheme()]
		if !ok || id.GetValue() == "" {
			continue
		}
		held, found, err := l.heldBy(o, objectType, id.GetValue())
		if err != nil {
			return nil, err
		}
		// A version may hold the identifier instead: it names no publication.
		if _, err := store.ParseID(store.PublicationID, held); found && err == nil {
			return l.GetPublication(ctx, held)
		}
	}
	return nil, o.kind(store.NotFound, nil)
}

// heldBy reads an index heldBy writes; an id the world state cannot hold is
// held by nothing.
func (l *ledger) heldBy(o op, objectType string, attrs ...string) (string, bool, error) {
	k, err := l.kv.Key(objectType, attrs...)
	if err != nil {
		return "", false, nil
	}
	var rec heldBy
	found, err := l.load(o, k, &rec)
	return rec.ID, found, err
}

// putPaper holds a paper to a valid id and a topic and
// publication the registry holds, and its id and its publication to once per
// topic.
func (l *ledger) putPaper(o op, record *v1.Paper) error {
	id, topicID, publicationID := record.GetId(), record.GetTopicId(), record.GetPublicationId()
	if err := validID(o, store.PaperID, id); err != nil {
		return err
	}
	if topicID == "" || publicationID == "" {
		return o.kind(store.InvalidContent, nil)
	}
	hasTopic, err := l.registry.HasTopic(topicID)
	if err != nil {
		return o.wrap(err)
	}
	hasPublication, err := l.registry.HasPublication(publicationID)
	if err != nil {
		return o.wrap(err)
	}
	if !hasTopic || !hasPublication {
		return o.kind(store.InvalidContent, nil)
	}
	k, err := l.key(o, paperType, topicID, id)
	if err != nil {
		return err
	}
	includes, err := l.key(o, includesType, topicID, publicationID)
	if err != nil {
		return err
	}
	for _, hk := range []string{k, includes} {
		if err := l.free(o, hk); err != nil {
			return err
		}
	}
	if err := l.put(o, k, record); err != nil {
		return err
	}
	return l.put(o, includes, heldBy{ID: id})
}

// Papers is the ledger's papers, which take no caller.
type Papers struct{ *ledger }

func NewPapers(kv KV, registry Registry, policy signing.Policy) *Papers {
	return &Papers{New(kv, registry, policy)}
}

// CreatePaper needs the author the service minted: nothing here can check it.
func (u *Papers) CreatePaper(_ context.Context, record *v1.Paper) error {
	const o = op("CreatePaper")
	if record.GetAuthorId() == "" {
		return o.kind(store.InvalidContent, nil)
	}
	return u.putPaper(o, record)
}

func (u *Papers) GetPaper(_ context.Context, topicID, paperID string) (*v1.Paper, error) {
	return read[*v1.Paper](u.ledger, "GetPaper", paperType, topicID, paperID)
}

func (u *Papers) ListPapers(_ context.Context, topicID string) ([]*v1.Paper, error) {
	return list[*v1.Paper](u.ledger, "ListPapers", paperType, topicID)
}

func (u *Papers) FindPaper(ctx context.Context, topicID, publicationID string) (*v1.Paper, error) {
	const o = op("FindPaper")
	id, found, err := u.heldBy(o, includesType, topicID, publicationID)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, o.kind(store.NotFound, nil)
	}
	return u.GetPaper(ctx, topicID, id)
}
