package agentdevice

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"

	"github.com/JunDavd/gentle-mobile-hub/internal/domain"
)

type fakeRunner struct {
	mu       sync.Mutex
	lookPath map[string]string
	runFn    func(ctx context.Context, name string, args []string) (domain.CommandResult, error)
	calls    [][]string
}

func (f *fakeRunner) Run(ctx context.Context, name string, args ...string) (domain.CommandResult, error) {
	return f.RunWithEnv(ctx, nil, name, args...)
}

func (f *fakeRunner) RunWithEnv(ctx context.Context, _ []string, name string, args ...string) (domain.CommandResult, error) {
	f.mu.Lock()
	f.calls = append(f.calls, append([]string{name}, args...))
	fn := f.runFn
	f.mu.Unlock()

	if fn != nil {
		return fn(ctx, name, args)
	}
	return domain.CommandResult{}, nil
}

func (f *fakeRunner) LookPath(name string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if p, ok := f.lookPath[name]; ok {
		return p, nil
	}
	return "", fmt.Errorf("%w: %s", domain.ErrToolUnavailable, name)
}

func TestDriverExecuteActions(t *testing.T) {
	tests := []struct {
		name       string
		req        domain.ActionRequest
		stdout     string
		wantArgs   []string
		wantOutput string
	}{
		{
			name: "snapshot",
			req: domain.ActionRequest{
				DeviceID: "emulator-5554",
				Platform: domain.PlatformAndroid,
				Action:   domain.ActionSnapshot,
			},
			stdout:     "[e1] Button \"Login\"\n",
			wantArgs:   []string{"snapshot", "--platform", "android", "--device", "emulator-5554"},
			wantOutput: "[e1] Button \"Login\"",
		},
		{
			name: "press",
			req: domain.ActionRequest{
				DeviceID: "UDID-1",
				Platform: domain.PlatformIOS,
				Action:   domain.ActionPress,
				Target:   "@e1",
			},
			stdout:     "pressed @e1\n",
			wantArgs:   []string{"press", "--platform", "ios", "--device", "UDID-1", "@e1"},
			wantOutput: "pressed @e1",
		},
		{
			name: "fill",
			req: domain.ActionRequest{
				DeviceID: "emulator-5554",
				Platform: domain.PlatformAndroid,
				Action:   domain.ActionFill,
				Target:   "@email",
				Text:     "alice@example.com",
			},
			stdout:     "filled @email\n",
			wantArgs:   []string{"fill", "--platform", "android", "--device", "emulator-5554", "@email", "alice@example.com"},
			wantOutput: "filled @email",
		},
		{
			name: "open",
			req: domain.ActionRequest{
				DeviceID:  "UDID-1",
				Platform:  domain.PlatformIOS,
				Action:    domain.ActionOpen,
				PackageID: "com.example.app",
			},
			stdout:     "opened com.example.app\n",
			wantArgs:   []string{"open", "--platform", "ios", "--device", "UDID-1", "com.example.app"},
			wantOutput: "opened com.example.app",
		},
		{
			name: "logs",
			req: domain.ActionRequest{
				DeviceID: "emulator-5554",
				Platform: domain.PlatformAndroid,
				Action:   domain.ActionLogs,
			},
			stdout:     "INFO app started\n",
			wantArgs:   []string{"logs", "--platform", "android", "--device", "emulator-5554"},
			wantOutput: "INFO app started",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var gotName string
			var gotArgs []string
			runner := &fakeRunner{
				lookPath: map[string]string{"agent-device": "/usr/local/bin/agent-device"},
				runFn: func(_ context.Context, name string, args []string) (domain.CommandResult, error) {
					gotName = name
					gotArgs = append([]string(nil), args...)
					return domain.CommandResult{Stdout: tt.stdout}, nil
				},
			}

			d := New(runner, Options{})
			res, err := d.Execute(context.Background(), tt.req)
			if err != nil {
				t.Fatalf("Execute() error = %v", err)
			}
			if gotName != "/usr/local/bin/agent-device" {
				t.Fatalf("binary = %q, want /usr/local/bin/agent-device", gotName)
			}
			if !reflect.DeepEqual(gotArgs, tt.wantArgs) {
				t.Fatalf("args = %v, want %v", gotArgs, tt.wantArgs)
			}
			if res.Output != tt.wantOutput {
				t.Fatalf("Output = %q, want %q", res.Output, tt.wantOutput)
			}
		})
	}
}

func TestDriverExecuteScreenshotReadsPNGAndCleansUpTempFile(t *testing.T) {
	tmpDir := t.TempDir()
	pngBytes := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x01}
	var capturedPath string

	runner := &fakeRunner{
		lookPath: map[string]string{"agent-device": "/usr/local/bin/agent-device"},
		runFn: func(_ context.Context, _ string, args []string) (domain.CommandResult, error) {
			if len(args) != 6 || args[0] != "screenshot" {
				return domain.CommandResult{ExitCode: 1}, fmt.Errorf("unexpected screenshot args: %v", args)
			}
			capturedPath = args[5]
			if err := os.WriteFile(capturedPath, pngBytes, 0o600); err != nil {
				return domain.CommandResult{ExitCode: 1}, err
			}
			return domain.CommandResult{Stdout: "saved screenshot\n"}, nil
		},
	}

	d := New(runner, Options{TempDir: tmpDir})
	res, err := d.Execute(context.Background(), domain.ActionRequest{
		DeviceID: "emulator-5554",
		Platform: domain.PlatformAndroid,
		Action:   domain.ActionScreenshot,
	})
	if err != nil {
		t.Fatalf("Execute(screenshot) error = %v", err)
	}
	if res.MIMEType != "image/png" {
		t.Fatalf("MIMEType = %q, want image/png", res.MIMEType)
	}
	if !reflect.DeepEqual(res.ImagePNG, pngBytes) {
		t.Fatalf("ImagePNG = %x, want %x", res.ImagePNG, pngBytes)
	}
	if filepath.Dir(capturedPath) != tmpDir {
		t.Fatalf("screenshot path %q not inside TempDir %q", capturedPath, tmpDir)
	}
	if _, err := os.Stat(capturedPath); !os.IsNotExist(err) {
		t.Fatalf("expected temp screenshot file %q to be deleted, stat err = %v", capturedPath, err)
	}
}

func TestDriverExecuteValidationAndMissingBinary(t *testing.T) {
	tests := []struct {
		name     string
		lookPath map[string]string
		req      domain.ActionRequest
		wantErr  error
	}{
		{
			name:     "empty device id",
			lookPath: map[string]string{"agent-device": "/usr/bin/agent-device"},
			req:      domain.ActionRequest{Platform: domain.PlatformAndroid, Action: domain.ActionSnapshot},
			wantErr:  domain.ErrInvalidInput,
		},
		{
			name:     "flag injection device id",
			lookPath: map[string]string{"agent-device": "/usr/bin/agent-device"},
			req:      domain.ActionRequest{DeviceID: "--help", Platform: domain.PlatformAndroid, Action: domain.ActionSnapshot},
			wantErr:  domain.ErrInvalidInput,
		},
		{
			name:     "invalid platform",
			lookPath: map[string]string{"agent-device": "/usr/bin/agent-device"},
			req:      domain.ActionRequest{DeviceID: "dev1", Platform: "symbian", Action: domain.ActionSnapshot},
			wantErr:  domain.ErrUnsupportedPlatform,
		},
		{
			name:     "invalid action",
			lookPath: map[string]string{"agent-device": "/usr/bin/agent-device"},
			req:      domain.ActionRequest{DeviceID: "dev1", Platform: domain.PlatformAndroid, Action: "reboot"},
			wantErr:  domain.ErrInvalidInput,
		},
		{
			name:     "press missing target",
			lookPath: map[string]string{"agent-device": "/usr/bin/agent-device"},
			req:      domain.ActionRequest{DeviceID: "dev1", Platform: domain.PlatformAndroid, Action: domain.ActionPress},
			wantErr:  domain.ErrInvalidInput,
		},
		{
			name:     "press flag injection target",
			lookPath: map[string]string{"agent-device": "/usr/bin/agent-device"},
			req:      domain.ActionRequest{DeviceID: "dev1", Platform: domain.PlatformAndroid, Action: domain.ActionPress, Target: "-x"},
			wantErr:  domain.ErrInvalidInput,
		},
		{
			name:     "fill missing target",
			lookPath: map[string]string{"agent-device": "/usr/bin/agent-device"},
			req:      domain.ActionRequest{DeviceID: "dev1", Platform: domain.PlatformAndroid, Action: domain.ActionFill, Text: "hi"},
			wantErr:  domain.ErrInvalidInput,
		},
		{
			name:     "fill missing text",
			lookPath: map[string]string{"agent-device": "/usr/bin/agent-device"},
			req:      domain.ActionRequest{DeviceID: "dev1", Platform: domain.PlatformAndroid, Action: domain.ActionFill, Target: "@input"},
			wantErr:  domain.ErrInvalidInput,
		},
		{
			name:     "open missing packageId",
			lookPath: map[string]string{"agent-device": "/usr/bin/agent-device"},
			req:      domain.ActionRequest{DeviceID: "dev1", Platform: domain.PlatformIOS, Action: domain.ActionOpen},
			wantErr:  domain.ErrInvalidInput,
		},
		{
			name:     "open flag injection packageId",
			lookPath: map[string]string{"agent-device": "/usr/bin/agent-device"},
			req:      domain.ActionRequest{DeviceID: "dev1", Platform: domain.PlatformIOS, Action: domain.ActionOpen, PackageID: "--evil"},
			wantErr:  domain.ErrInvalidInput,
		},
		{
			name:     "missing binary returns ErrToolUnavailable",
			lookPath: map[string]string{},
			req:      domain.ActionRequest{DeviceID: "dev1", Platform: domain.PlatformAndroid, Action: domain.ActionSnapshot},
			wantErr:  domain.ErrToolUnavailable,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runner := &fakeRunner{lookPath: tt.lookPath}
			d := New(runner, Options{})
			_, err := d.Execute(context.Background(), tt.req)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Execute() error = %v, want %v", err, tt.wantErr)
			}
		})
	}
}

func TestDriverDoctor(t *testing.T) {
	okDriver := New(&fakeRunner{lookPath: map[string]string{"agent-device": "/usr/local/bin/agent-device"}}, Options{})
	check := okDriver.Doctor(context.Background())
	if !check.OK || check.Name != "agent-device" {
		t.Fatalf("Doctor() = %+v, want OK=true Name=agent-device", check)
	}

	missingDriver := New(&fakeRunner{lookPath: map[string]string{}}, Options{})
	check = missingDriver.Doctor(context.Background())
	if check.OK || check.Name != "agent-device" {
		t.Fatalf("Doctor() = %+v, want OK=false Name=agent-device", check)
	}
}

func TestDriverNpmShim(t *testing.T) {
	root := filepath.Join(t.TempDir(), "AppData", "Roaming", "npm")
	pkg := filepath.Join(root, "node_modules", "agent-device")
	if err := os.MkdirAll(pkg, 0755); err != nil {
		t.Fatal(err)
	}
	entry := filepath.Join(pkg, "cli.js")
	if err := os.WriteFile(filepath.Join(pkg, "package.json"), []byte(`{"bin":{"agent-device":"./cli.js"}}`), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(entry, nil, 0644); err != nil {
		t.Fatal(err)
	}
	r := &fakeRunner{lookPath: map[string]string{"agent-device": filepath.Join(root, "agent-device.CMD")}}
	d := New(r, Options{})
	d.resolver.Windows = true
	req := domain.ActionRequest{Platform: domain.PlatformAndroid, DeviceID: "emu", Action: domain.ActionFill, Target: "input", Text: `a & "b" | %PATH%`}
	if d.Doctor(t.Context()).OK {
		t.Error("Doctor reported ready without Node")
	}
	if _, err := d.Execute(t.Context(), req); !errors.Is(err, domain.ErrToolUnavailable) || len(r.calls) != 0 {
		t.Errorf("missing Node: err=%v calls=%q", err, r.calls)
	}
	node := filepath.Join(root, "Node JS", "node.exe")
	r.lookPath["node.exe"] = node
	if !d.Doctor(t.Context()).OK {
		t.Error("Doctor rejected valid npm installation")
	}
	if _, err := d.Execute(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	want := [][]string{{node, entry, "fill", "--platform", "android", "--device", "emu", "input", req.Text}}
	if !reflect.DeepEqual(r.calls, want) {
		t.Fatalf("calls=%q want %q", r.calls, want)
	}
}
