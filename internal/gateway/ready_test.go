package gateway

import (
	"context"
	"testing"

	"github.com/metacensus/library-api/go/store"
)

func TestReady(t *testing.T) {
	tests := []struct {
		name    string
		fake    *fakeContract
		wantErr bool
	}{
		{name: "success - the chaincode answers", fake: &fakeContract{out: mustRecord(t, user)}},
		{name: "success - the chaincode knows no such user", fake: &fakeContract{err: errNoUser}},
		{name: "failure - the peer is unreachable", fake: &fakeContract{err: context.DeadlineExceeded}, wantErr: true},
		{name: "failure - an unclassified error", fake: &fakeContract{err: errBoom}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			check := Ready(storeOver(tt.fake))
			err := check.Ping(context.Background())
			if (err != nil) != tt.wantErr {
				t.Fatalf("Ping error = %v, want error %t", err, tt.wantErr)
			}
		})
	}
}

var errNoUser = store.Errf(store.NotFound, "GetUser", nil)
