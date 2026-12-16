package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/JunDavd/gentle-mobile-hub/internal/domain"
)

func emptyEnv(string) string {
	return ""
}

func mapEnv(values map[string]string) func(string) string {
	return func(key string) string {
		return values[key]
	}
}

type fakeRunner struct {
	paths map[string]string
	runs  map[string]domain.CommandResult
	errs  map[string]error
}

func (f *fakeRunner) Run(_ context.Context, name string, args ...string) (domain.CommandResult, error) {
	key := name
	if len(args) > 0 {
		key += " " + strings.Join(args, " ")
	}
	if err, ok := f.errs[key]; ok {
		return f.runs[key], err
	}
	if res, ok := f.runs[key]; ok {
		return res, nil
	}
	return domain.CommandResult{}, fmt.Errorf("unexpected command %q", key)
}

func (f *fakeRunner) RunWithEnv(ctx context.Context, _ []string, name string, args ...string) (domain.CommandResult, error) {
	return f.Run(ctx, name, args...)
}

func (f *fakeRunner) LookPath(name string) (string, error) {
	if p, ok := f.paths[name]; ok {
		return p, nil
	}
	return "", fmt.Errorf("%w: %s", domain.ErrToolUnavailable, name)
}

// syncBuffer is a concurrency-safe buffer that notifies listeners when a substring appears.
type syncBuffer struct {
	mu      sync.Mutex
	buf     bytes.Buffer
	notify  chan struct{}
	trigger string
	fired   bool
}

func newSyncBuffer(trigger string) *syncBuffer {
	return &syncBuffer{
		notify:  make(chan struct{}),
		trigger: trigger,
	}
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n, err := b.buf.Write(p)
	if !b.fired && b.trigger != "" && strings.Contains(b.buf.String(), b.trigger) {
		b.fired = true
		close(b.notify)
	}
	return n, err
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestRunBasicSubcommands(t *testing.T) {
	expectedVersion := fmt.Sprintf("gentle-mobile-hub %s (%s/%s)\n", version, runtime.GOOS, runtime.GOARCH)

	tests := []struct {
		name           string
		args           []string
		wantCode       int
		wantStdout     string
		wantStdoutSubs []string
		wantStderrSubs []string
	}{
		{
			name:       "version subcommand prints version and target",
			args:       []string{"version"},
			wantCode:   0,
			wantStdout: expectedVersion,
		},
		{
			name:     "double-dash help prints usage and exits 0",
			args:     []string{"--help"},
			wantCode: 0,
			wantStdoutSubs: []string{
				"Usage:",
				"serve",
				"doctor",
				"version",
			},
		},
		{
			name:     "short help flag prints usage and exits 0",
			args:     []string{"-h"},
			wantCode: 0,
			wantStdoutSubs: []string{
				"Usage:",
				"serve",
				"doctor",
				"version",
			},
		},
		{
			name:     "help subcommand prints usage and exits 0",
			args:     []string{"help"},
			wantCode: 0,
			wantStdoutSubs: []string{
				"Usage:",
				"serve",
				"doctor",
				"version",
			},
		},
		{
			name:     "unknown subcommand prints error and usage to stderr and exits 2",
			args:     []string{"bogus-cmd"},
			wantCode: 2,
			wantStderrSubs: []string{
				"unknown command",
				"bogus-cmd",
				"Usage:",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := run(context.Background(), tt.args, emptyEnv, &stdout, &stderr)
			if code != tt.wantCode {
				t.Fatalf("exit code = %d, want %d (stdout=%q stderr=%q)", code, tt.wantCode, stdout.String(), stderr.String())
			}
			if tt.wantStdout != "" && stdout.String() != tt.wantStdout {
				t.Fatalf("stdout = %q, want %q", stdout.String(), tt.wantStdout)
			}
			for _, sub := range tt.wantStdoutSubs {
				if !strings.Contains(stdout.String(), sub) {
					t.Errorf("stdout %q missing %q", stdout.String(), sub)
				}
			}
			for _, sub := range tt.wantStderrSubs {
				if !strings.Contains(stderr.String(), sub) {
					t.Errorf("stderr %q missing %q", stderr.String(), sub)
				}
			}
		})
	}
}

func TestRunDoctorTextAndJSON(t *testing.T) {
	tests := []struct {
		name           string
		args           []string
		goos           string
		runner         domain.CommandRunner
		wantCode       int
		wantStdoutSubs []string
		wantJSONReady  *bool
		wantAndroidOK  *bool
		wantIOSOK      *bool
	}{
		{
			name: "android base without ffmpeg reports missing preview and exits 1",
			args: []string{"doctor"},
			goos: "linux",
			runner: &fakeRunner{
				paths: map[string]string{
					"adb":             "/sdk/platform-tools/adb",
					"emulator":        "/sdk/emulator/emulator",
					"agent-device":    "/usr/local/bin/agent-device",
					"expo-device-hub": "/usr/local/bin/expo-device-hub",
				},
			},
			wantCode: 1,
			wantStdoutSubs: []string{
				"Android: base=true preview=false",
				"Automation: true",
				"Status: not ready",
				"Install ffmpeg",
				"[MISSING] ffmpeg",
				"[OK]",
				"adb",
				"emulator",
				"[INFO]",
				"ffmpeg",
				"ios-simctl",
				"agent-device",
				"expo-device-hub",
			},
		},
		{
			name: "ios usable on darwin exits 0 even without android SDK",
			args: []string{"doctor"},
			goos: "darwin",
			runner: &fakeRunner{
				paths: map[string]string{
					"xcrun":           "/usr/bin/xcrun",
					"agent-device":    "/usr/local/bin/agent-device",
					"expo-device-hub": "/usr/local/bin/expo-device-hub",
				},
				runs: map[string]domain.CommandResult{
					"xcrun --find simctl": {Stdout: "/Applications/Xcode.app/Contents/Developer/usr/bin/simctl\n"},
				},
			},
			wantCode: 0,
			wantStdoutSubs: []string{
				"iOS: base=true preview=true",
				"Status: ready (usable platforms: ios)",
				"[MISSING]",
				"adb",
				"emulator",
				"[OK]",
				"ios-simctl",
				"agent-device",
				"expo-device-hub",
			},
		},
		{
			name: "no usable platform prints actionable guidance and exits 1",
			args: []string{"doctor"},
			goos: "linux",
			runner: &fakeRunner{
				paths: map[string]string{},
			},
			wantCode: 1,
			wantStdoutSubs: []string{
				"[MISSING]",
				"adb",
				"emulator",
				"[INFO]",
				"ios-simctl",
				"agent-device",
				"expo-device-hub",
				"ANDROID_HOME",
			},
		},
		{
			name: "doctor --json outputs structured JSON report when usable",
			args: []string{"doctor", "--json"},
			goos: "linux",
			runner: &fakeRunner{
				paths: map[string]string{
					"adb":             "/sdk/platform-tools/adb",
					"emulator":        "/sdk/emulator/emulator",
					"ffmpeg":          "/usr/bin/ffmpeg",
					"agent-device":    "/usr/local/bin/agent-device",
					"expo-device-hub": "/usr/local/bin/expo-device-hub",
				},
			},
			wantCode:      0,
			wantJSONReady: boolPtr(true),
			wantAndroidOK: boolPtr(true),
			wantIOSOK:     boolPtr(false),
		},
		{
			name: "doctor --json outputs guidance and exits 1 when no platform is usable",
			args: []string{"doctor", "--json"},
			goos: "linux",
			runner: &fakeRunner{
				paths: map[string]string{},
			},
			wantCode:      1,
			wantJSONReady: boolPtr(false),
			wantAndroidOK: boolPtr(false),
			wantIOSOK:     boolPtr(false),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			deps := cliDeps{
				runner: tt.runner,
				goos:   tt.goos,
				stat:   func(string) bool { return false },
				exists: func(string) bool { return false },
			}
			code := runWithDeps(context.Background(), tt.args, emptyEnv, &stdout, &stderr, deps)
			if code != tt.wantCode {
				t.Fatalf("exit code = %d, want %d (stdout=%q stderr=%q)", code, tt.wantCode, stdout.String(), stderr.String())
			}
			if tt.wantJSONReady != nil {
				var rep doctorReport
				if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
					t.Fatalf("invalid JSON output: %v (raw=%q)", err, stdout.String())
				}
				if rep.Ready != *tt.wantJSONReady {
					t.Errorf("report.Ready = %v, want %v", rep.Ready, *tt.wantJSONReady)
				}
				if rep.AndroidUsable != *tt.wantAndroidOK {
					t.Errorf("report.AndroidUsable = %v, want %v", rep.AndroidUsable, *tt.wantAndroidOK)
				}
				if rep.IOSUsable != *tt.wantIOSOK {
					t.Errorf("report.IOSUsable = %v, want %v", rep.IOSUsable, *tt.wantIOSOK)
				}
				if len(rep.Checks) < 6 {
					t.Errorf("len(report.Checks) = %d, want >= 6", len(rep.Checks))
				}
				return
			}

			out := stdout.String()
			for _, sub := range tt.wantStdoutSubs {
				if !strings.Contains(out, sub) {
					t.Errorf("stdout missing %q:\n%s", sub, out)
				}
			}
		})
	}
}

func TestRunDoctorCapabilities(t *testing.T) {
	for _, tt := range []struct {
		name, missing              string
		androidPreview, iosPreview bool
		automation, ready          bool
	}{
		{"both complete", "", true, true, true, true},
		{"only iOS complete", "ffmpeg", false, true, true, true},
		{"no streaming", "expo-device-hub", false, false, true, false},
		{"no automation", "agent-device", true, true, false, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			paths := make(map[string]string)
			for _, tool := range []string{"adb", "emulator", "xcrun", "ffmpeg", "expo-device-hub", "agent-device"} {
				if tool != tt.missing {
					paths[tool] = "/bin/" + tool
				}
			}
			deps := cliDeps{
				goos: "darwin",
				runner: &fakeRunner{paths: paths, runs: map[string]domain.CommandResult{
					"xcrun --find simctl": {Stdout: "/bin/simctl\n"},
				}},
				stat:   func(string) bool { return false },
				exists: func(string) bool { return false },
			}
			var stdout, stderr bytes.Buffer
			code := runWithDeps(context.Background(), []string{"doctor", "--json"}, emptyEnv, &stdout, &stderr, deps)
			wantCode := 1
			if tt.ready {
				wantCode = 0
			}
			if code != wantCode || stderr.Len() != 0 {
				t.Errorf("exit=%d want %d, stderr=%q", code, wantCode, stderr.String())
			}
			var report map[string]any
			if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
				t.Fatal(err)
			}
			for key, want := range map[string]bool{
				"androidUsable": true, "iosUsable": true, "ready": tt.ready,
				"androidPreview": tt.androidPreview, "iosPreview": tt.iosPreview, "automation": tt.automation,
			} {
				if report[key] != want {
					t.Errorf("%s=%v want %v", key, report[key], want)
				}
			}
			if strings.Contains(stdout.String(), "Install Xcode") || strings.Contains(stdout.String(), "optional, improves") {
				t.Errorf("misleading guidance: %s", stdout.String())
			}
		})
	}
}

func TestRunDoctorPublicEntrypointJSON(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{"doctor", "--json"}, emptyEnv, &stdout, &stderr)
	if code != 0 && code != 1 {
		t.Fatalf("unexpected doctor exit code %d (stderr=%q)", code, stderr.String())
	}
	var rep doctorReport
	if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
		t.Fatalf("run(doctor --json) produced invalid JSON: %v (stdout=%q)", err, stdout.String())
	}
	seen := make(map[string]bool, len(rep.Checks))
	for _, c := range rep.Checks {
		seen[c.Name] = true
	}
	for _, required := range []string{"adb", "emulator", "ffmpeg", "ios-simctl", "agent-device", "expo-device-hub"} {
		if !seen[required] {
			t.Errorf("doctor report missing check %q", required)
		}
	}
}

func TestRunServeFailsNonLoopbackWithoutToken(t *testing.T) {
	tests := []struct {
		name string
		args []string
		env  map[string]string
	}{
		{
			name: "CLI --addr 0.0.0.0 without token fails",
			args: []string{"serve", "--addr", "0.0.0.0:8787", "--artifact-dir", t.TempDir()},
		},
		{
			name: "env GENTLE_MOBILE_ADDR non-loopback without token fails",
			args: []string{"serve", "--artifact-dir", t.TempDir()},
			env: map[string]string{
				"GENTLE_MOBILE_ADDR": "100.64.0.10:8787",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			var stdout, stderr bytes.Buffer
			code := run(ctx, tt.args, mapEnv(tt.env), &stdout, &stderr)
			if code == 0 {
				t.Fatalf("expected non-zero exit code, got 0 (stdout=%q stderr=%q)", stdout.String(), stderr.String())
			}
			if !strings.Contains(stderr.String(), "GENTLE_MOBILE_TOKEN") {
				t.Errorf("stderr %q does not mention GENTLE_MOBILE_TOKEN", stderr.String())
			}
		})
	}
}

func TestRunServeLifecycleAndShutdown(t *testing.T) {
	const secretToken = "super-secret-bearer-token-987654"

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	stdout := newSyncBuffer("listening on http://")
	var stderr bytes.Buffer

	artifactDir := t.TempDir()
	doneCh := make(chan int, 1)
	go func() {
		doneCh <- run(
			ctx,
			[]string{
				"serve",
				"--addr", "127.0.0.1:0",
				"--token", secretToken,
				"--idle-ttl", "5m",
				"--artifact-dir", artifactDir,
			},
			emptyEnv,
			stdout,
			&stderr,
		)
	}()

	select {
	case <-stdout.notify:
	case code := <-doneCh:
		t.Fatalf("serve exited prematurely with code %d (stdout=%q stderr=%q)", code, stdout.String(), stderr.String())
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatalf("timed out waiting for server to start (stdout=%q stderr=%q)", stdout.String(), stderr.String())
	}

	out := stdout.String()
	baseURL := extractListenURL(out)
	if baseURL == "" {
		cancel()
		t.Fatalf("could not parse listen URL from stdout:\n%s", out)
	}

	for _, endpoint := range []string{"/mcp", "/v1/artifacts", "/healthz"} {
		if !strings.Contains(out, endpoint) {
			t.Errorf("startup output missing endpoint %q:\n%s", endpoint, out)
		}
	}

	// Verify GET /healthz returns 200 OK with expected JSON payload.
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(baseURL + "/healthz")
	if err != nil {
		cancel()
		t.Fatalf("GET /healthz failed: %v", err)
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		cancel()
		t.Fatalf("read /healthz body failed: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		cancel()
		t.Fatalf("GET /healthz status = %d, want 200 (body=%q)", resp.StatusCode, string(body))
	}

	var health map[string]string
	if err := json.Unmarshal(body, &health); err != nil {
		cancel()
		t.Fatalf("unmarshal /healthz JSON failed: %v (body=%q)", err, string(body))
	}
	if health["status"] != "ok" {
		t.Errorf("health.status = %q, want %q", health["status"], "ok")
	}
	if health["version"] != version {
		t.Errorf("health.version = %q, want %q", health["version"], version)
	}

	// Verify /mcp rejects unauthenticated request when token is configured.
	unauthResp, err := client.Post(baseURL+"/mcp", "application/json", strings.NewReader(`{}`))
	if err != nil {
		cancel()
		t.Fatalf("POST /mcp failed: %v", err)
	}
	_ = unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Errorf("unauthenticated POST /mcp status = %d, want 401", unauthResp.StatusCode)
	}

	// Trigger graceful shutdown via context cancellation.
	cancel()

	select {
	case code := <-doneCh:
		if code != 0 {
			t.Fatalf("serve exit code after cancel = %d, want 0 (stdout=%q stderr=%q)", code, stdout.String(), stderr.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for graceful shutdown")
	}

	// Ensure raw Bearer token was NEVER logged to stdout or stderr.
	if strings.Contains(stdout.String(), secretToken) {
		t.Errorf("raw Bearer token leaked in stdout")
	}
	if strings.Contains(stderr.String(), secretToken) {
		t.Errorf("raw Bearer token leaked in stderr")
	}
}

func extractListenURL(output string) string {
	const marker = "listening on "
	idx := strings.Index(output, marker)
	if idx < 0 {
		return ""
	}
	rest := output[idx+len(marker):]
	if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
		rest = rest[:nl]
	}
	return strings.TrimSpace(rest)
}

func boolPtr(v bool) *bool {
	return &v
}
