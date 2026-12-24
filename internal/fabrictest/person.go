// Package fabrictest is what the suites share: a software passkey, and under the
// integration and artifact tags, Microfab.
package fabrictest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"fmt"
	"testing"
	"time"

	v1 "github.com/metacensus/library-api/go/metacensus/v1"
	"github.com/metacensus/library-api/go/signing"
	"github.com/metacensus/library-api/go/store/storetest"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// SignedAt is when a Person signs, and what a record a test drafts carries as
// recorded, so every signature lies inside store.SignatureWindow.
var SignedAt = time.Unix(1_700_000_000, 0).UTC()

// Person is a software passkey: a key that signs what a participant's
// authenticator would.
type Person struct {
	key       *ecdsa.PrivateKey
	KeyID     string
	PublicKey string // as SignUpRequest.public_key carries it
}

// NewPerson generates a fresh key.
func NewPerson(t *testing.T) Person {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate a key: %v", err)
	}
	keyID, err := signing.KeyID(&key.PublicKey)
	if err != nil {
		t.Fatalf("thumbprint the key: %v", err)
	}
	publicKey, err := signing.EncodePublicKey(&key.PublicKey)
	if err != nil {
		t.Fatalf("encode the key: %v", err)
	}
	return Person{key: key, KeyID: keyID, PublicKey: publicKey}
}

func (p Person) Sign(t *testing.T, origin string, content proto.Message) (*v1.Interpretation, *v1.Signature) {
	t.Helper()
	return p.SignAt(t, origin, content, SignedAt)
}

// SignAt is Sign at a time the test chooses: a record the service mints
// carries its own clock's recorded.
func (p Person) SignAt(t *testing.T, origin string, content proto.Message, when time.Time) (*v1.Interpretation, *v1.Signature) {
	t.Helper()
	interp := signing.Interpretation(content)
	at := timestamppb.New(when)
	challenge, err := signing.UserChallenge(content, interp, p.KeyID, at)
	if err != nil {
		t.Fatalf("compute the challenge: %v", err)
	}
	authData := signing.AuthenticatorData(storetest.RPID, signing.FlagUP|signing.FlagUV)
	assertion, err := signing.Assert(p.key, challenge, authData, signing.ClientData{Type: signing.TypeGet, Origin: origin})
	if err != nil {
		t.Fatalf("assert: %v", err)
	}
	return interp, &v1.Signature{KeyId: p.KeyID, Time: at, Assertion: assertion}
}

// Assert signs challenge as the key's authenticator would, with the clientData
// type and the flags authData carries.
func (p Person) Assert(t *testing.T, typ, origin string, challenge []byte, flags byte) *v1.Signature_Assertion {
	t.Helper()
	assertion, err := signing.Assert(p.key, challenge, signing.AuthenticatorData(storetest.RPID, flags), signing.ClientData{Type: typ, Origin: origin})
	if err != nil {
		t.Fatalf("assert: %v", err)
	}
	return assertion
}

func (p Person) User(t *testing.T, origin, id, email string) *v1.UserSigned {
	t.Helper()
	content := &v1.User{Name: "Integration", Email: email, Country: "GB"}
	interp, sig := p.Sign(t, origin, content)
	return &v1.UserSigned{
		Id:             id,
		Recorded:       timestamppb.New(SignedAt),
		Content:        content,
		Interpretation: interp,
		UserSignature:  sig,
	}
}

// Unique is kind plus a random suffix, so tests sharing a ledger never collide.
func Unique(kind string) string { return fmt.Sprintf("%s-%s", kind, rand.Text()) }
