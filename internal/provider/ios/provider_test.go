package ios

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/JunDavd/gentle-mobile-hub/internal/domain"
)

type fakeRunner struct {
	mu       sync.Mutex
	lookPath map[string]string
	handlers []func(name string, args []string) (domain.CommandResult, error, bool)
	calls    [][]string
}

func (f *fakeRunner) Run(ctx context.Context, name string, args ...string) (domain.CommandResult, error) {
	return f.RunWithEnv(ctx, nil, name, args...)
}

func (f *fakeRunner) RunWithEnv(ctx context.Context, _ []string, name string, args ...string) (domain.CommandResult, error) {
	f.mu.Lock()
	f.calls = append(f.calls, append([]string{name}, args...))
	handlers := append([]func(string, []string) (domain.CommandResult, error, bool)(nil), f.handlers...)
	f.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return domain.CommandResult{ExitCode: -1}, err
	}
	for _, h := range handlers {
		if res, err, ok := h(name, args); ok {
			return res, err
		}
	}
	return domain.CommandResult{ExitCode: -1}, fmt.Errorf("unexpected command: %s %v", name, args)
}

func (f *fakeRunner) LookPath(name string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if p, ok := f.lookPath[name]; ok {
		return p, nil
	}
	return "", fmt.Errorf("%w: %s", domain.ErrToolUnavailable, name)
}

const sampleSimctlJSON = `{
  "devices": {
    "com.apple.CoreSimulator.SimRuntime.iOS-18-2": [
      {
        "udid": "11111111-2222-3333-4444-555555555555",
        "name": "iPhone 16 Pro",
        "state": "Shutdown",
        "isAvailable": true
      },
      {
        "udid": "AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE",
        "name": "iPhone 16",
        "state": "Booted",
        "isAvailable": true
      },
      {
        "udid": "99999999-9999-9999-9999-999999999999",
        "name": "Unavailable Phone",
        "state": "Shutdown",
        "isAvailable": false
      }
    ],
    "com.apple.CoreSimulator.SimRuntime.iOS-17-5": [
      {
        "udid": "66666666-7777-8888-9999-000000000000",
        "name": "iPad Air",
        "state": "Shutdown",
        "isAvailable": true
      }
    ]
  }
}`

func TestProviderNonDarwinRejection(t *testing.T) {
	for _, goos := range []string{"linux", "windows"} {
		t.Run(goos, func(t *testing.T) {
			p := New(&fakeRunner{}, Options{GOOS: goos})
			if p.Platform() != domain.PlatformIOS {
				t.Fatalf("Platform() = %q, want %q", p.Platform(), domain.PlatformIOS)
			}

			if _, err := p.List(context.Background()); !errors.Is(err, domain.ErrUnsupportedPlatform) {
				t.Fatalf("List() error = %v, want ErrUnsupportedPlatform", err)
			}
			if _, err := p.Boot(context.Background(), "iPhone 16"); !errors.Is(err, domain.ErrUnsupportedPlatform) {
				t.Fatalf("Boot() error = %v, want ErrUnsupportedPlatform", err)
			}
			if err := p.Install(context.Background(), "udid", "/tmp/app.ipa"); !errors.Is(err, domain.ErrUnsupportedPlatform) {
				t.Fatalf("Install() error = %v, want ErrUnsupportedPlatform", err)
			}
			if err := p.Shutdown(context.Background(), "udid"); !errors.Is(err, domain.ErrUnsupportedPlatform) {
				t.Fatalf("Shutdown() error = %v, want ErrUnsupportedPlatform", err)
			}

			checks := p.Doctor(context.Background())
			if len(checks) != 1 {
				t.Fatalf("len(Doctor()) = %d, want 1", len(checks))
			}
			if checks[0].Required || checks[0].OK {
				t.Fatalf("Doctor()[0] = %+v, want Required=false OK=false", checks[0])
			}
			if !strings.Contains(strings.ToLower(checks[0].Detail), "macos") {
				t.Fatalf("Doctor()[0].Detail = %q, want mention of macOS", checks[0].Detail)
			}
		})
	}
}

func TestProviderDarwinList(t *testing.T) {
	runner := &fakeRunner{
		lookPath: map[string]string{"xcrun": "/usr/bin/xcrun"},
		handlers: []func(string, []string) (domain.CommandResult, error, bool){
			func(name string, args []string) (domain.CommandResult, error, bool) {
				if name == "xcrun" && strings.Join(args, " ") == "simctl list devices available -j" {
					return domain.CommandResult{Stdout: sampleSimctlJSON}, nil, true
				}
				return domain.CommandResult{}, nil, false
			},
		},
	}

	p := New(runner, Options{GOOS: "darwin"})
	devices, err := p.List(context.Background())
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(devices) != 3 {
		t.Fatalf("len(devices) = %d, want 3 (unavailable filtered out): %+v", len(devices), devices)
	}

	byID := map[string]domain.Device{}
	for _, d := range devices {
		byID[d.ID] = d
	}

	d1 := byID["11111111-2222-3333-4444-555555555555"]
	if d1.Name != "iPhone 16 Pro" || d1.State != domain.StateShutdown || d1.OSVersion != "iOS 18.2" || d1.Platform != domain.PlatformIOS {
		t.Fatalf("device 1 = %+v", d1)
	}

	d2 := byID["AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE"]
	if d2.Name != "iPhone 16" || d2.State != domain.StateBooted || d2.OSVersion != "iOS 18.2" {
		t.Fatalf("device 2 = %+v", d2)
	}

	d3 := byID["66666666-7777-8888-9999-000000000000"]
	if d3.Name != "iPad Air" || d3.OSVersion != "iOS 17.5" {
		t.Fatalf("device 3 = %+v", d3)
	}
}

func TestProviderDarwinBoot(t *testing.T) {
	tests := []struct {
		name           string
		idOrName       string
		wantBootCalled bool
		wantID         string
		wantErr        error
	}{
		{
			name:           "boot by name when shutdown",
			idOrName:       "iPhone 16 Pro",
			wantBootCalled: true,
			wantID:         "11111111-2222-3333-4444-555555555555",
		},
		{
			name:           "boot by UDID when shutdown",
			idOrName:       "66666666-7777-8888-9999-000000000000",
			wantBootCalled: true,
			wantID:         "66666666-7777-8888-9999-000000000000",
		},
		{
			name:           "idempotent when already booted",
			idOrName:       "iPhone 16",
			wantBootCalled: false,
			wantID:         "AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE",
		},
		{
			name:     "unknown simulator returns ErrNotFound",
			idOrName: "iPhone 99",
			wantErr:  domain.ErrNotFound,
		},
		{
			name:     "flag injection rejected",
			idOrName: "--all",
			wantErr:  domain.ErrInvalidInput,
		},
		{
			name:     "empty input rejected",
			idOrName: "  ",
			wantErr:  domain.ErrInvalidInput,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			bootCalled := false
			waited := false
			runner := &fakeRunner{
				lookPath: map[string]string{"xcrun": "/usr/bin/xcrun"},
				handlers: []func(string, []string) (domain.CommandResult, error, bool){
					func(name string, args []string) (domain.CommandResult, error, bool) {
						if name == "xcrun" && strings.Join(args, " ") == "simctl list devices available -j" {
							return domain.CommandResult{Stdout: sampleSimctlJSON}, nil, true
						}
						return domain.CommandResult{}, nil, false
					},
					func(name string, args []string) (domain.CommandResult, error, bool) {
						if name == "xcrun" && strings.Join(args, " ") == "simctl bootstatus "+tt.wantID {
							waited = true
							return domain.CommandResult{}, nil, true
						}
						if name == "xcrun" && len(args) == 3 && args[0] == "simctl" && args[1] == "boot" {
							bootCalled = true
							if args[2] != tt.wantID {
								return domain.CommandResult{ExitCode: 1}, fmt.Errorf("booted wrong udid %q", args[2]), true
							}
							return domain.CommandResult{}, nil, true
						}
						return domain.CommandResult{}, nil, false
					},
				},
			}

			p := New(runner, Options{GOOS: "darwin"})
			dev, err := p.Boot(context.Background(), tt.idOrName)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("Boot(%q) error = %v, want %v", tt.idOrName, err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Boot(%q) unexpected error = %v", tt.idOrName, err)
			}
			if !waited {
				t.Fatal("missing bootstatus")
			}
			if bootCalled != tt.wantBootCalled {
				t.Fatalf("bootCalled = %v, want %v", bootCalled, tt.wantBootCalled)
			}
			if dev.ID != tt.wantID || dev.State != domain.StateBooted {
				t.Fatalf("Boot() = %+v, want ID=%s State=booted", dev, tt.wantID)
			}
		})
	}
}

func TestProviderDarwinInstallShutdownDoctor(t *testing.T) {
	runner := &fakeRunner{
		lookPath: map[string]string{"xcrun": "/usr/bin/xcrun"},
		handlers: []func(string, []string) (domain.CommandResult, error, bool){
			func(name string, args []string) (domain.CommandResult, error, bool) {
				if name == "/usr/bin/plutil" && args[len(args)-1] == "/tmp/App.app/Info.plist" {
					return domain.CommandResult{Stdout: "iPhoneSimulator"}, nil, true
				}
				if name == "xcrun" && strings.Join(args, " ") == "simctl install UDID-1 /tmp/App.app" {
					return domain.CommandResult{}, nil, true
				}
				if name == "xcrun" && strings.Join(args, " ") == "simctl shutdown UDID-1" {
					return domain.CommandResult{}, nil, true
				}
				if name == "xcrun" && strings.Join(args, " ") == "--find simctl" {
					return domain.CommandResult{Stdout: "/Applications/Xcode.app/Contents/Developer/usr/bin/simctl\n"}, nil, true
				}
				return domain.CommandResult{}, nil, false
			},
		},
	}

	p := New(runner, Options{GOOS: "darwin"})

	if err := p.Install(context.Background(), "UDID-1", "/tmp/App.app"); err != nil {
		t.Fatalf("Install() error = %v", err)
	}
	if err := p.Install(context.Background(), "-bad", "/tmp/App.app"); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("Install() flag injection error = %v, want ErrInvalidInput", err)
	}
	if err := p.Shutdown(context.Background(), "UDID-1"); err != nil {
		t.Fatalf("Shutdown() error = %v", err)
	}
	if err := p.Shutdown(context.Background(), "-all"); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("Shutdown() flag injection error = %v, want ErrInvalidInput", err)
	}

	checks := p.Doctor(context.Background())
	if len(checks) == 0 || !checks[0].OK {
		t.Fatalf("Doctor() = %+v, want OK check on darwin", checks)
	}
}
