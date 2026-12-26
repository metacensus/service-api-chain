package chaincode

import (
	"testing"

	"github.com/metacensus/service-api-chain/internal/wire"
)

// A paged scan is only for the reads that filter a scan: Fabric refuses a
// paged query in a transaction that writes.
func TestPaged(t *testing.T) {
	want := map[string]bool{wire.ListTopicVotes: true, wire.ListMemberTopics: true}
	for _, fn := range []string{
		wire.CreateAccount, wire.GetUser, wire.ListUsers, wire.CreateTopic, wire.ListTopics, wire.CreateProp, wire.ListProps,
		wire.SetVote, wire.ListVotes, wire.ListTopicVotes, wire.ListMembers, wire.GetMember, wire.ListMemberTopics,
		wire.ListPapers, wire.CreateProtocolRegistration, wire.ListProtocolRegistrations, wire.GetKey, "",
	} {
		if got := paged(fn); got != want[fn] {
			t.Errorf("paged(%q) = %v, want %v", fn, got, want[fn])
		}
	}
}
