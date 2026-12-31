// Package keyrequests holds key requests, a new device's unsigned,
// short-lived asks to add its key to an account (the lifetime `go/service`
// sets), in the memory of one API process. They never reach Fabric: a request
// is not a record of the ledger and expires before a block's worth of history
// would matter.
//
// A request made on one API replica is not seen by another, so the API runs as
// one replica, as its sessions already require
// (https://github.com/metacensus/service-api-chain/issues/5).
package keyrequests

import (
	"context"
	"crypto/subtle"
	"slices"
	"sync"
	"time"

	v1 "github.com/metacensus/library-api/go/metacensus/v1"
	"github.com/metacensus/library-api/go/signing"
	"github.com/metacensus/library-api/go/store"
	"google.golang.org/protobuf/proto"
)

// Store implements store.KeyRequests. It is safe for concurrent use.
type Store struct {
	now    func() time.Time
	policy signing.Policy

	mu       sync.Mutex
	requests map[string]*entry
}

// entry is a stored key request, the verifier of the session it was created
// for, and whether that session was taken.
type entry struct {
	request  *v1.KeyRequest
	verifier string
	spent    bool
}

// New returns an empty Store. now is the clock a request's expiry is read
// against, the service's own; policy is what a possession must satisfy, the
// ledger's for users.
func New(now func() time.Time, policy signing.Policy) *Store {
	return &Store{now: now, policy: policy, requests: map[string]*entry{}}
}

// live is the request with the id, unless it has expired. The caller holds mu.
func (s *Store) live(id string) (*entry, bool) {
	e, ok := s.requests[id]
	if !ok || !s.now().Before(e.request.GetExpires().AsTime()) {
		return nil, false
	}
	return e, true
}

func (s *Store) CreateKeyRequest(_ context.Context, create store.KeyRequestCreate) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id := range s.requests {
		if _, ok := s.live(id); !ok {
			delete(s.requests, id)
		}
	}
	req := create.Request
	if _, taken := s.requests[req.GetId()]; taken {
		return store.AlreadyExists
	}
	if !s.possesses(req) {
		return store.SignatureInvalid
	}
	if err := store.Timely(&v1.Signature{Time: req.GetPossession().GetTime()}, req.GetRecorded()); err != nil {
		return err
	}
	s.requests[req.GetId()] = &entry{request: clone(req), verifier: create.SessionVerifier}
	return nil
}

func (s *Store) GetKeyRequest(_ context.Context, id string) (*v1.KeyRequest, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.live(id)
	if !ok {
		return nil, store.NotFound
	}
	return clone(e.request), nil
}

func (s *Store) SpendKeyRequest(_ context.Context, spend store.KeyRequestSpend) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.live(spend.ID)
	if !ok {
		return store.NotFound
	}
	if subtle.ConstantTimeCompare([]byte(spend.SessionVerifier), []byte(e.verifier)) != 1 {
		return store.Unauthenticated
	}
	if e.spent {
		return store.AlreadyExists
	}
	e.spent = true
	return nil
}

// KeyRequestHoldsKey reports whether a live request, spent or not, holds a key
// whose key_id, its public key's thumbprint, is among keyIDs.
func (s *Store) KeyRequestHoldsKey(_ context.Context, keyIDs []string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id := range s.requests {
		e, ok := s.live(id)
		if !ok {
			continue
		}
		pub, err := signing.DecodePublicKey(e.request.GetPublicKey())
		if err != nil {
			continue
		}
		if keyID, err := signing.KeyID(pub); err == nil && slices.Contains(keyIDs, keyID) {
			return true, nil
		}
	}
	return false, nil
}

// possesses reports whether the request's possession is its key's proof over
// the account it names: signing.VerifyUser over Key{public_key,
// credential_id, user_id}, key_id the key's thumbprint, under the policy the
// ledger holds a user's signature to.
func (s *Store) possesses(req *v1.KeyRequest) bool {
	pub, err := signing.DecodePublicKey(req.GetPublicKey())
	if err != nil {
		return false
	}
	keyID, err := signing.KeyID(pub)
	if err != nil {
		return false
	}
	content := &v1.Key{PublicKey: req.GetPublicKey(), CredentialId: req.GetCredentialId(), UserId: req.GetUserId()}
	possession := req.GetPossession()
	sig := &v1.Signature{KeyId: keyID, Time: possession.GetTime(), Assertion: possession.GetAssertion()}
	return signing.VerifyUser(pub, content, signing.Interpretation(content), sig, s.policy) == nil
}

// clone: a write after the call must not reach what was stored.
func clone[M proto.Message](m M) M { return proto.Clone(m).(M) }
