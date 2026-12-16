package expohub_test

import (
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/JunDavd/gentle-mobile-hub/internal/stream/expohub"
)

type stubBindProc struct {
	stdout io.ReadCloser
	stderr io.ReadCloser
	done   chan struct{}
}

func (p *stubBindProc) Stdout() io.ReadCloser { return p.stdout }
func (p *stubBindProc) Stderr() io.ReadCloser { return p.stderr }
func (p *stubBindProc) Wait() error           { <-p.done; return nil }
func (p *stubBindProc) Kill() error {
	select {
	case <-p.done:
	default:
		close(p.done)
	}
	return nil
}

func TestSupervisorReadyzProbesSpecificBindHost(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.2:0")
	if err != nil {
		t.Skipf("cannot bind 127.0.0.2 in this environment: %v", err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port

	mux := http.NewServeMux()
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	defer srv.Close()

	sup := expohub.New(expohub.Options{
		BindHost:     "127.0.0.2",
		Port:         port,
		Binary:       "true",
		ReadyTimeout: 500 * time.Millisecond,
		PollInterval: 50 * time.Millisecond,
		Starter: func(_ context.Context, _ string, _ ...string) (expohub.Process, error) {
			return &stubBindProc{
				stdout: io.NopCloser(strings.NewReader("Preview: http://127.0.0.2/?token=tok123\n")),
				stderr: io.NopCloser(strings.NewReader("")),
				done:   make(chan struct{}),
			}, nil
		},
	})

	_, tok, err := sup.EnsureRunning(context.Background())
	if err != nil {
		t.Fatalf("EnsureRunning failed when bound to specific IP 127.0.0.2: %v", err)
	}
	if tok != "tok123" {
		t.Fatalf("token = %q, want tok123", tok)
	}
	_ = sup.Stop(context.Background())
}
