package keyrequests_test

import (
	"testing"
	"time"

	"github.com/metacensus/library-api/go/signing"
	"github.com/metacensus/library-api/go/store"
	"github.com/metacensus/library-api/go/store/storetest"

	"github.com/metacensus/service-api-chain/internal/keyrequests"
)

var _ store.KeyRequests = (*keyrequests.Store)(nil)

func TestStore_Conformance(t *testing.T) {
	storetest.RunKeyRequests(t, storetest.KeyRequestsHarness{
		Open: func(*testing.T) store.KeyRequests {
			return keyrequests.New(time.Now, signing.ParticipantPolicy(storetest.Origin))
		},
		Signatures:      storetest.Hard,
		Concurrent:      true,
		SessionVerifier: true,
	})
}
