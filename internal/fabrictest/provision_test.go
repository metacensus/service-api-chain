//go:build integration || artifact

package fabrictest

import (
	"context"
	"errors"
	"testing"
)

func TestUntilReady(t *testing.T) {
	notReady, other := errors.New("rpc error: code = Unimplemented"), errors.New("rpc error: code = PermissionDenied")
	tests := []struct {
		name      string
		answers   []error
		wantErr   error
		wantCalls int
	}{
		{name: "success - retries while not ready", answers: []error{notReady, notReady, nil}, wantCalls: 3},
		{name: "error - any other error fails at once", answers: []error{other, nil}, wantErr: other, wantCalls: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			err := untilReady(context.Background(), "Unimplemented", func() error {
				calls++
				return tt.answers[calls-1]
			})
			if !errors.Is(err, tt.wantErr) {
				t.Errorf("err = %v, want %v", err, tt.wantErr)
			}
			if calls != tt.wantCalls {
				t.Errorf("calls = %d, want %d", calls, tt.wantCalls)
			}
		})
	}
}
