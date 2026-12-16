package expohub

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/JunDavd/gentle-mobile-hub/internal/domain"
)

type fakeProcess struct {
	stdoutR *io.PipeReader
	stdoutW *io.PipeWriter
	stderrR *io.PipeReader
	stderrW *io.PipeWriter
	done    chan error
	once    sync.Once
	killed  atomic.Bool
}

func newFakeProcess() *fakeProcess {
	sr, sw := io.Pipe()
	er, ew := io.Pipe()
	return &fakeProcess{
		stdoutR: sr,
		stdoutW: sw,
		stderrR: er,
		stderrW: ew,
		done:    make(chan error, 1),
	}
}

func (p *fakeProcess) Stdout() io.ReadCloser { return p.stdoutR }
func (p *fakeProcess) Stderr() io.ReadCloser { return p.stderrR }
func (p *fakeProcess) Wait() error           { return <-p.done }
func (p *fakeProcess) Kill() error {
	p.killed.Store(true)
	p.finish(nil)
	return nil
}

func (p *fakeProcess) finish(err error) {
	p.once.Do(func() {
		_ = p.stdoutW.Close()
		_ = p.stderrW.Close()
		p.done <- err
	})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type fakeRunner struct {
	lookPath map[string]string
}

func (f *fakeRunner) Run(_ context.Context, _ string, _ ...string) (domain.CommandResult, error) {
	return domain.CommandResult{}, nil
}
func (f *fakeRunner) RunWithEnv(_ context.Context, _ []string, _ string, _ ...string) (domain.CommandResult, error) {
	return domain.CommandResult{}, nil
}
func (f *fakeRunner) LookPath(name string) (string, error) {
	if p, ok := f.lookPath[name]; ok {
		return p, nil
	}
	return "", fmt.Errorf("%w: %s", domain.ErrToolUnavailable, name)
}

func TestSupervisorEnsureRunningPreviewURLAndStop(t *testing.T) {
	var startCalls atomic.Int32
	var gotName string
	var gotArgs []string
	var proc *fakeProcess

	var readyAttempts atomic.Int32
	httpClient := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.URL.String() != "http://127.0.0.1:3400/readyz" {
				t.Errorf("unexpected readyz URL: %s", req.URL.String())
			}
			if readyAttempts.Add(1) < 2 {
				return &http.Response{
					StatusCode: http.StatusServiceUnavailable,
					Body:       io.NopCloser(strings.NewReader("starting")),
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader("ok")),
			}, nil
		}),
	}

	sup := New(Options{
		BindHost:     "0.0.0.0",
		PublicHost:   "mac-studio.tail123.ts.net",
		Port:         3400,
		PollInterval: time.Millisecond,
		ReadyTimeout: 2 * time.Second,
		HTTPClient:   httpClient,
		Runner:       &fakeRunner{lookPath: map[string]string{"expo-device-hub": "/usr/local/bin/expo-device-hub"}},
		Starter: func(_ context.Context, name string, args ...string) (Process, error) {
			startCalls.Add(1)
			gotName = name
			gotArgs = append([]string(nil), args...)
			proc = newFakeProcess()
			go func() {
				_, _ = io.WriteString(proc.stdoutW, "expo-device-hub listening at http://0.0.0.0:3400/?token=abc123_XYZ\n")
			}()
			return proc, nil
		},
	})

	baseURL, token, err := sup.EnsureRunning(context.Background())
	if err != nil {
		t.Fatalf("EnsureRunning() error = %v", err)
	}
	if token != "abc123_XYZ" {
		t.Fatalf("token = %q, want abc123_XYZ", token)
	}
	if baseURL != "http://mac-studio.tail123.ts.net:3400" {
		t.Fatalf("baseURL = %q, want http://mac-studio.tail123.ts.net:3400", baseURL)
	}
	if gotName != "/usr/local/bin/expo-device-hub" {
		t.Fatalf("binary = %q, want /usr/local/bin/expo-device-hub", gotName)
	}
	wantArgs := []string{"--host", "0.0.0.0", "--port", "3400", "--require-token"}
	if !reflect.DeepEqual(gotArgs, wantArgs) {
		t.Fatalf("args = %v, want %v", gotArgs, wantArgs)
	}

	// Second EnsureRunning is idempotent and does not spawn a second process.
	baseURL2, token2, err := sup.EnsureRunning(context.Background())
	if err != nil {
		t.Fatalf("second EnsureRunning() error = %v", err)
	}
	if startCalls.Load() != 1 {
		t.Fatalf("startCalls = %d, want 1", startCalls.Load())
	}
	if baseURL2 != baseURL || token2 != token {
		t.Fatalf("idempotent EnsureRunning returned (%q, %q), want (%q, %q)", baseURL2, token2, baseURL, token)
	}

	// PreviewURL substitutes PublicHost safely.
	preview, err := sup.PreviewURL(context.Background(), domain.Device{ID: "emulator-5554"})
	if err != nil {
		t.Fatalf("PreviewURL() error = %v", err)
	}
	if preview != "http://mac-studio.tail123.ts.net:3400/?token=abc123_XYZ" {
		t.Fatalf("PreviewURL() = %q", preview)
	}

	// Stop kills the supervised process cleanly.
	if err := sup.Stop(context.Background()); err != nil {
		t.Fatalf("Stop() error = %v", err)
	}
	if !proc.killed.Load() {
		t.Fatal("expected process to be killed on Stop")
	}
	// Second Stop is idempotent.
	if err := sup.Stop(context.Background()); err != nil {
		t.Fatalf("second Stop() error = %v", err)
	}
}

func TestSupervisorPreviewURLHostFallback(t *testing.T) {
	tests := []struct {
		name       string
		bindHost   string
		publicHost string
		port       int
		wantURL    string
	}{
		{
			name:     "defaults to 127.0.0.1 when bind is 0.0.0.0 and publicHost empty",
			bindHost: "0.0.0.0",
			port:     3400,
			wantURL:  "http://127.0.0.1:3400/?token=tok1",
		},
		{
			name:     "uses bindHost when non-wildcard and publicHost empty",
			bindHost: "127.0.0.1",
			port:     4500,
			wantURL:  "http://127.0.0.1:4500/?token=tok1",
		},
		{
			name:       "uses IPv6 publicHost with brackets",
			bindHost:   "127.0.0.1",
			publicHost: "::1",
			port:       3400,
			wantURL:    "http://[::1]:3400/?token=tok1",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			httpClient := &http.Client{
				Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(strings.NewReader("ok")),
					}, nil
				}),
			}
			sup := New(Options{
				BindHost:     tt.bindHost,
				PublicHost:   tt.publicHost,
				Port:         tt.port,
				PollInterval: time.Millisecond,
				ReadyTimeout: time.Second,
				HTTPClient:   httpClient,
				Runner:       &fakeRunner{lookPath: map[string]string{"expo-device-hub": "/bin/expo-device-hub"}},
				Starter: func(_ context.Context, _ string, _ ...string) (Process, error) {
					p := newFakeProcess()
					go func() {
						_, _ = io.WriteString(p.stderrW, "Session URL: http://localhost/?token=tok1\n")
					}()
					return p, nil
				},
			})
			defer func() { _ = sup.Stop(context.Background()) }()

			got, err := sup.PreviewURL(context.Background(), domain.Device{ID: "dev1"})
			if err != nil {
				t.Fatalf("PreviewURL() error = %v", err)
			}
			if got != tt.wantURL {
				t.Fatalf("PreviewURL() = %q, want %q", got, tt.wantURL)
			}
		})
	}
}

func TestSupervisorProcessExitsBeforeReady(t *testing.T) {
	httpClient := &http.Client{
		Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
			return nil, errors.New("connection refused")
		}),
	}
	sup := New(Options{
		Port:         3400,
		PollInterval: time.Millisecond,
		ReadyTimeout: time.Second,
		HTTPClient:   httpClient,
		Runner:       &fakeRunner{lookPath: map[string]string{"expo-device-hub": "/bin/expo-device-hub"}},
		Starter: func(_ context.Context, _ string, _ ...string) (Process, error) {
			p := newFakeProcess()
			go func() {
				_, _ = io.WriteString(p.stderrW, "fatal: port in use\n")
				p.finish(errors.New("exit status 1"))
			}()
			return p, nil
		},
	})

	if _, _, err := sup.EnsureRunning(context.Background()); err == nil {
		t.Fatal("EnsureRunning() expected error when process exits early, got nil")
	}
}

func TestSupervisorDoctor(t *testing.T) {
	okSup := New(Options{
		Runner: &fakeRunner{lookPath: map[string]string{"expo-device-hub": "/usr/local/bin/expo-device-hub"}},
	})
	check := okSup.Doctor(context.Background())
	if !check.OK || check.Name != "expo-device-hub" {
		t.Fatalf("Doctor() = %+v, want OK=true Name=expo-device-hub", check)
	}

	missingSup := New(Options{
		Runner: &fakeRunner{lookPath: map[string]string{}},
	})
	check = missingSup.Doctor(context.Background())
	if check.OK || check.Name != "expo-device-hub" {
		t.Fatalf("Doctor() = %+v, want OK=false Name=expo-device-hub", check)
	}
}

func TestSupervisorNpmShim(t *testing.T) {
	root := filepath.Join(t.TempDir(), "tool chain", "node_modules")
	pkg := filepath.Join(root, "expo-device-hub")
	if err := os.MkdirAll(pkg, 0755); err != nil {
		t.Fatal(err)
	}
	entry := filepath.Join(pkg, "start.mjs")
	if err := os.WriteFile(filepath.Join(pkg, "package.json"), []byte(`{"bin":"start.mjs"}`), 0644); err != nil {
		t.Fatal(err)
	}
	node := filepath.Join(root, "node.exe")
	r := &fakeRunner{lookPath: map[string]string{
		"expo-device-hub": filepath.Join(root, ".bin", "expo-device-hub.cmd"),
		"node.exe":        node,
	}}
	var calls [][]string
	stop := errors.New("stop after capturing argv")
	s := New(Options{Runner: r, Starter: func(_ context.Context, name string, args ...string) (Process, error) {
		calls = append(calls, append([]string{name}, args...))
		return nil, stop
	}})
	s.resolver.Windows = true
	if s.Doctor(t.Context()).OK {
		t.Error("Doctor reported ready without an entrypoint")
	}
	if _, _, err := s.EnsureRunning(t.Context()); !errors.Is(err, domain.ErrToolUnavailable) || len(calls) != 0 {
		t.Errorf("missing entrypoint: err=%v calls=%q", err, calls)
	}
	if err := os.WriteFile(entry, nil, 0644); err != nil {
		t.Fatal(err)
	}
	if !s.Doctor(t.Context()).OK {
		t.Error("Doctor rejected valid npm installation")
	}
	if _, _, err := s.EnsureRunning(t.Context()); !errors.Is(err, stop) {
		t.Fatal(err)
	}
	want := [][]string{{node, entry, "--host", "127.0.0.1", "--port", "3400", "--require-token"}}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls=%q want %q", calls, want)
	}
}
