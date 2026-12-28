package gateway

import (
	"context"
	"errors"
	"time"

	"github.com/metacensus/library-api/go/kit"
	"github.com/metacensus/library-api/go/store"
)

// readyProbe is a user id no one holds: asking for it reaches the chaincode on
// the users channel, which answers that no such user exists.
const readyProbe = "ready-probe"

// Ready is the readiness check of the gateway over s: the peer answers a read
// on the users channel. A refusal of the probe by the chaincode is an answer;
// an unreachable peer, an expired deadline or a failure with no Kind is not.
func Ready(s store.Store) kit.Check {
	return kit.Check{
		Name:    "gateway",
		Timeout: 3 * time.Second,
		Ping: func(ctx context.Context) error {
			_, err := s.GetUser(ctx, readyProbe)
			if err == nil || errors.Is(err, store.NotFound) || errors.Is(err, store.InvalidContent) {
				return nil
			}
			return err
		},
	}
}
