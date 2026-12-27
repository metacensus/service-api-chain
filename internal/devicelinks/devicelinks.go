// Package devicelinks holds device links, the unsigned, short-lived rows (the
// lifetime `go/service` sets) that add a device to an account, in the memory
// of one API process. They never
// reach Fabric: a link is not a record of the ledger and expires before a
// block's worth of history would matter.
//
// A link made on one API replica is not seen by another, so the API runs as
// one replica, as its sessions already require
// (https://github.com/metacensus/service-api-chain/issues/5).
package devicelinks

import (
	"context"
	"slices"
	"sync"
	"time"

	v1 "github.com/metacensus/library-api/go/metacensus/v1"
	"github.com/metacensus/library-api/go/signing"
	"github.com/metacensus/library-api/go/store"
	"google.golang.org/protobuf/proto"
)

// Store implements store.DeviceLinks. It is safe for concurrent use.
type Store struct {
	now    func() time.Time
	policy signing.Policy

	mu    sync.Mutex
	links map[string]*v1.DeviceLink
}

// New returns an empty Store. now is the clock a link's expiry is read
// against, the service's own; policy is what a possession must satisfy, the
// ledger's for users.
func New(now func() time.Time, policy signing.Policy) *Store {
	return &Store{now: now, policy: policy, links: map[string]*v1.DeviceLink{}}
}

// live is the link with the id, unless it has expired. The caller holds mu.
func (s *Store) live(id string) (*v1.DeviceLink, bool) {
	l, ok := s.links[id]
	if !ok || !s.now().Before(l.GetExpires().AsTime()) {
		return nil, false
	}
	return l, true
}

func (s *Store) CreateDeviceLink(_ context.Context, link *v1.DeviceLink) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, l := range s.links {
		if !s.now().Before(l.GetExpires().AsTime()) {
			delete(s.links, id)
		}
	}
	if _, err := store.ParseID(store.DeviceLinkID, link.GetId()); err != nil {
		return err
	}
	if _, taken := s.links[link.GetId()]; taken {
		return store.AlreadyExists
	}
	for _, l := range s.links {
		if l.GetCode() == link.GetCode() {
			return store.AlreadyExists
		}
	}
	s.links[link.GetId()] = clone(link)
	return nil
}

func (s *Store) GetDeviceLink(_ context.Context, id string) (*v1.DeviceLink, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	l, ok := s.live(id)
	if !ok {
		return nil, store.NotFound
	}
	return clone(l), nil
}

func (s *Store) LookupDeviceLink(_ context.Context, code string) (*v1.DeviceLink, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id := range s.links {
		if l, ok := s.live(id); ok && l.GetCode() == code {
			return clone(l), nil
		}
	}
	return nil, store.NotFound
}

func (s *Store) ClaimDeviceLink(_ context.Context, id string, claim *v1.DeviceLinkClaim) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	l, ok := s.live(id)
	if !ok {
		return store.NotFound
	}
	if l.GetState() != v1.DeviceLink_Pending {
		return store.AlreadyExists
	}
	l.State, l.Claim = v1.DeviceLink_Claimed, clone(claim)
	return nil
}

func (s *Store) ProveDeviceLink(_ context.Context, id string, possession *v1.DeviceLinkPossession) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	l, ok := s.live(id)
	if !ok {
		return store.NotFound
	}
	switch l.GetState() {
	case v1.DeviceLink_Pending:
		return store.InvalidContent
	case v1.DeviceLink_Proven:
		return store.AlreadyExists
	}
	if !s.possesses(l, possession) {
		return store.SignatureInvalid
	}
	if err := store.Timely(&v1.Signature{Time: possession.GetTime()}, possession.GetRecorded()); err != nil {
		return err
	}
	l.State, l.Possession = v1.DeviceLink_Proven, clone(possession)
	return nil
}

// DeviceLinkHoldsKey reports whether a live link, in any state, holds a key
// whose key_id, its public key's thumbprint, is among keyIDs.
func (s *Store) DeviceLinkHoldsKey(_ context.Context, keyIDs []string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id := range s.links {
		l, ok := s.live(id)
		if !ok {
			continue
		}
		pub, err := signing.DecodePublicKey(l.GetPublicKey())
		if err != nil {
			continue
		}
		if keyID, err := signing.KeyID(pub); err == nil && slices.Contains(keyIDs, keyID) {
			return true, nil
		}
	}
	return false, nil
}

// possesses reports whether possession is the link's key's proof over the
// account that claimed it: signing.VerifyUser over Key{public_key,
// credential_id, claim.user_id}, key_id the key's thumbprint, under the
// policy the ledger holds a user's signature to.
func (s *Store) possesses(l *v1.DeviceLink, possession *v1.DeviceLinkPossession) bool {
	pub, err := signing.DecodePublicKey(l.GetPublicKey())
	if err != nil {
		return false
	}
	keyID, err := signing.KeyID(pub)
	if err != nil {
		return false
	}
	content := &v1.Key{PublicKey: l.GetPublicKey(), CredentialId: l.GetCredentialId(), UserId: l.GetClaim().GetUserId()}
	sig := &v1.Signature{KeyId: keyID, Time: possession.GetTime(), Assertion: possession.GetAssertion()}
	return signing.VerifyUser(pub, content, signing.Interpretation(content), sig, s.policy) == nil
}

// clone: a write after the call must not reach what was stored.
func clone[M proto.Message](m M) M { return proto.Clone(m).(M) }
