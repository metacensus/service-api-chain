package main

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/metacensus/library-api/go/kit"
	v1 "github.com/metacensus/library-api/go/metacensus/v1"
	"github.com/metacensus/library-api/go/store"

	"github.com/metacensus/service-api-chain/internal/config"
)

// probeStore stands for the gateway's store: GetUser, which readiness reads,
// answers err.
type probeStore struct {
	store.Store
	mu  sync.Mutex
	err error
}

func (s *probeStore) GetUser(context.Context, string) (*v1.UserSigned, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return nil, s.err
}

func (s *probeStore) set(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.err = err
}

// syncBuffer holds the access log while the server writes it and the test reads it.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	return port
}

// get returns the status and request id header of a GET to url.
func get(t *testing.T, url string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := kit.NewClient(5 * time.Second).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := kit.ReadAll(resp.Body, 1<<20); err != nil {
		t.Fatal(err)
	}
	if err := resp.Body.Close(); err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, resp.Header.Get(kit.RequestIDHeader)
}

// TestServe holds the process to the kit: /healthz answers, /readyz fails
// while the gateway is down and passes once it is up, every request carries an
// X-Request-Id, and the access log names the request and its id.
func TestServe(t *testing.T) {
	st := &probeStore{err: store.Errf(store.Unavailable, "GetUser", context.DeadlineExceeded)}
	logs := &syncBuffer{}
	port := freePort(t)
	cfg := config.Service{Port: port, AllowedOrigins: []string{"https://app.example"}}

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- serve(ctx, cfg, st, nil, kit.NewLogger(logs)) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("serve: %v", err)
		}
	})

	base := "http://127.0.0.1:" + strconv.Itoa(port)
	deadline := time.Now().Add(5 * time.Second)
	for {
		conn, err := net.Dial("tcp", "127.0.0.1:"+strconv.Itoa(port))
		if err == nil {
			_ = conn.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("server never listened: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}

	status, id := get(t, base+"/healthz")
	if status != http.StatusOK {
		t.Errorf("/healthz = %d, want 200", status)
	}
	if id == "" {
		t.Errorf("/healthz carries no %s", kit.RequestIDHeader)
	}

	if status, _ := get(t, base+"/readyz"); status != http.StatusServiceUnavailable {
		t.Errorf("/readyz with the gateway down = %d, want 503", status)
	}

	st.set(store.Errf(store.NotFound, "GetUser", nil))
	if status, _ := get(t, base+"/readyz"); status != http.StatusOK {
		t.Errorf("/readyz with the gateway up = %d, want 200", status)
	}

	// The access line is written once the response is, so wait for it.
	for !strings.Contains(logs.String(), id) {
		if time.Now().After(deadline) {
			t.Fatalf("no access line names request id %s in:\n%s", id, logs.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if line := logs.String(); !strings.Contains(line, "/healthz") {
		t.Errorf("access line does not name the path:\n%s", line)
	}
}
