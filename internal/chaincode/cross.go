package chaincode

import (
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/hyperledger/fabric-chaincode-go/v2/shim"

	v1 "github.com/metacensus/library-api/go/metacensus/v1"
	"github.com/metacensus/library-api/go/store"

	"github.com/metacensus/service-api-chain/internal/channels"
	"github.com/metacensus/service-api-chain/internal/ledger"
	"github.com/metacensus/service-api-chain/internal/wire"
)

// Remote is ledger.Registry over a query failing with store.NotFound for an
// absent record.
type Remote func(channel, fn string, args ...string) ([]byte, error)

func (query Remote) Key(keyID string) (ledger.Key, bool, error) {
	out, err := query(channels.Users, wire.GetKey, keyID)
	if errors.Is(err, store.NotFound) {
		return ledger.Key{}, false, nil
	}
	if err != nil {
		return ledger.Key{}, false, err
	}
	items, err := wire.DecodeList(out)
	if err == nil && len(items) != 3 {
		err = fmt.Errorf("key has %d items, want 3", len(items))
	}
	key := ledger.Key{}
	if err == nil {
		key.Owner, key.PublicKey = string(items[0]), string(items[1])
		if len(items[2]) > 0 {
			key.Revoked, err = time.Parse(time.RFC3339Nano, string(items[2]))
		}
	}
	if err != nil {
		return ledger.Key{}, false, fmt.Errorf("%s: %w", wire.GetKey, err)
	}
	return key, true, nil
}

func (query Remote) Authorization(digest string) (string, bool, error) {
	out, err := query(channels.Users, wire.GetAuthorization, digest)
	if errors.Is(err, store.NotFound) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return string(out), true, nil
}

func (query Remote) HasTopic(topicID string) (bool, error) {
	_, err := query(channels.Topics, wire.GetTopic, topicID)
	if errors.Is(err, store.NotFound) {
		return false, nil
	}
	return err == nil, err
}

func (query Remote) HasPublication(publicationID string) (bool, error) {
	_, err := query(channels.Topics, wire.GetPublication, publicationID)
	if errors.Is(err, store.NotFound) {
		return false, nil
	}
	return err == nil, err
}

func (query Remote) HasUser(userID string) (bool, error) {
	_, err := query(channels.Users, wire.GetUser, userID)
	if errors.Is(err, store.NotFound) {
		return false, nil
	}
	return err == nil, err
}

func (query Remote) Members(topicID string) ([]*v1.Member, bool, error) {
	out, err := query(channels.Topics, wire.ListMembers, topicID)
	if errors.Is(err, store.NotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	members, err := wire.DecodeRecords[*v1.Member](out)
	if err != nil {
		return nil, false, fmt.Errorf("%s: %w", wire.ListMembers, err)
	}
	return members, true, nil
}

func invoke(stub shim.ChaincodeStubInterface, name string) Remote {
	return func(channel, fn string, args ...string) ([]byte, error) {
		invocation := append([][]byte{[]byte(fn)}, wire.EncodeStrings(args...)...)
		resp := stub.InvokeChaincode(name, invocation, channel)
		if resp.GetStatus() == http.StatusOK {
			return resp.GetPayload(), nil
		}
		cause := fmt.Errorf("%s on %s: %s", fn, channel, resp.GetMessage())
		if kind := wire.ParseKind(resp.GetMessage()); kind != "" {
			return nil, store.Errf(kind, fn, cause)
		}
		return nil, cause
	}
}
