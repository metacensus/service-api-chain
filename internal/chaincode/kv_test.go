package chaincode_test

import (
	"errors"
	"testing"

	"github.com/hyperledger/fabric-chaincode-go/v2/shim"
	"github.com/hyperledger/fabric-protos-go-apiv2/ledger/queryresult"
	"github.com/hyperledger/fabric-protos-go-apiv2/peer"

	v1 "github.com/metacensus/library-api/go/metacensus/v1"
	"github.com/metacensus/service-api-chain/internal/chaincode"
	"github.com/metacensus/service-api-chain/internal/wire"
)

type votePage struct {
	value  []byte
	closed bool
}

func (p *votePage) HasNext() bool { return p.value != nil }

func (p *votePage) Next() (*queryresult.KV, error) {
	v := p.value
	p.value = nil
	return &queryresult.KV{Value: v}, nil
}

func (p *votePage) Close() error {
	p.closed = true
	return nil
}

type voteStub struct {
	shim.ChaincodeStub
	t       *testing.T
	pages   []*votePage
	queries int
}

func (*voteStub) GetArgs() [][]byte { return wire.EncodeStrings(wire.ListMemberVotes, "t", "ada") }

func (*voteStub) InvokeChaincode(string, [][]byte, string) *peer.Response {
	return shim.Success(nil) // the topic exists
}

func (s *voteStub) GetStateByPartialCompositeKeyWithPagination(typ string, attrs []string, size int32, bookmark string) (shim.StateQueryIteratorInterface, *peer.QueryResponseMetadata, error) {
	if typ != "vote" || len(attrs) != 1 || attrs[0] != "t" || size <= 0 {
		s.t.Fatalf("unexpected paged query: %q %q size %d", typ, attrs, size)
	}
	s.queries++
	switch {
	case s.queries == 1 && bookmark == "":
		return s.pages[0], &peer.QueryResponseMetadata{Bookmark: "more"}, nil
	case s.queries == 2 && bookmark == "more" && s.pages[0].closed:
		if len(s.pages) == 1 {
			return nil, nil, errors.New("page unavailable")
		}
		return s.pages[1], &peer.QueryResponseMetadata{}, nil
	default:
		s.t.Fatalf("unexpected query %d with bookmark %q or previous page still open", s.queries, bookmark)
		return nil, nil, nil
	}
}

func TestListMemberVotesPages(t *testing.T) {
	const other = `{"content":{"topicId":"t","propId":"p1","userId":"bob"}}`
	const caller = `{"content":{"topicId":"t","propId":"p2","userId":"ada"}}`
	for _, tt := range []struct {
		name    string
		rows    []string
		queries int
		wantErr bool
	}{
		{"caller on second page", []string{other, caller}, 2, false},
		{"second query fails after a match", []string{caller}, 2, true},
		{"invalid record stops scan", []string{"{"}, 1, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			stub := &voteStub{t: t}
			for _, row := range tt.rows {
				stub.pages = append(stub.pages, &votePage{value: []byte(row)})
			}
			resp := chaincode.New(policy, "test").Invoke(stub)
			if stub.queries != tt.queries {
				t.Fatalf("queries = %d, want %d", stub.queries, tt.queries)
			}
			for i, p := range stub.pages {
				if !p.closed {
					t.Errorf("page %d left open", i+1)
				}
			}
			if tt.wantErr {
				if resp.Status == shim.OK || len(resp.Payload) != 0 {
					t.Fatalf("want error without partial results, got %v", resp)
				}
				return
			}
			votes, err := wire.DecodeRecords[*v1.VoteSigned](resp.Payload)
			if resp.Status != shim.OK || err != nil || len(votes) != 1 || votes[0].GetContent().GetUserId() != "ada" {
				t.Fatalf("want only the second vote, got %v (%v, %s)", votes, err, resp.Message)
			}
		})
	}
}
