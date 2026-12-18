package devicelinks_test

import (
	"testing"
	"time"

	"github.com/metacensus/library-api/go/signing"
	"github.com/metacensus/library-api/go/store"
	"github.com/metacensus/library-api/go/store/storetest"

	"github.com/metacensus/service-api-chain/internal/devicelinks"
)

var _ store.DeviceLinks = (*devicelinks.Store)(nil)

func TestStore_Conformance(t *testing.T) {
	storetest.RunDeviceLinks(t, storetest.DeviceLinksHarness{
		Open: func(*testing.T) store.DeviceLinks {
			return devicelinks.New(time.Now, signing.ParticipantPolicy(storetest.Origin))
		},
		Signatures: storetest.Hard,
		Concurrent: true,
	})
}
