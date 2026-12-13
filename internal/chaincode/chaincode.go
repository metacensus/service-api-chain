// Package chaincode runs internal/wire transactions against internal/ledger on a
// Fabric peer, and is held to ledger's determinism.
package chaincode

import (
	"github.com/hyperledger/fabric-chaincode-go/v2/shim"
	"github.com/hyperledger/fabric-protos-go-apiv2/peer"

	"github.com/metacensus/library-api/go/signing"

	"github.com/metacensus/service-api-chain/internal/wire"
)

func New(policy signing.Policy, name string) shim.Chaincode {
	return &cc{policy: policy, name: name}
}

type cc struct {
	policy signing.Policy
	name   string
}

func (*cc) Init(shim.ChaincodeStubInterface) *peer.Response { return shim.Success(nil) }

func (c *cc) Invoke(stub shim.ChaincodeStubInterface) *peer.Response {
	fn, args := "", stub.GetArgs()
	if len(args) > 0 {
		fn, args = string(args[0]), args[1:]
	}
	kv := stateKV{stub: stub, paginate: paged(fn)}
	out, err := Dispatch(kv, invoke(stub, c.name), c.policy, fn, args)
	if err != nil {
		return shim.Error(wire.ErrorMessage(err))
	}
	return shim.Success(out)
}

// paged is whether fn scans past the peer's query limit before filtering, which
// Fabric permits only in a read-only transaction: ListTopicVotes keeps one
// voter's votes out of a topic's, ListMemberTopics one member's out of every
// topic.
func paged(fn string) bool {
	switch fn {
	case wire.ListTopicVotes, wire.ListMemberTopics:
		return true
	}
	return false
}
