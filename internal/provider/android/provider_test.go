package android

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/JunDavd/gentle-mobile-hub/internal/domain"
)

type recordedCall struct {
	env  []string
	name string
	args []string
}

type fakeRunner struct {
	mu       sync.Mutex
	lookPath map[string]string
	handlers []func(name string, args []string) (domain.CommandResult, error, bool)
	calls    []recordedCall
}

func (f *fakeRunner) Run(ctx context.Context, name string, args ...string) (domain.CommandResult, error) {
	return f.RunWithEnv(ctx, nil, name, args...)
}

func (f *fakeRunner) RunWithEnv(ctx context.Context, env []string, name string, args ...string) (domain.CommandResult, error) {
	f.mu.Lock()
	f.calls = append(f.calls, recordedCall{
		env:  append([]string(nil), env...),
		name: name,
		args: append([]string(nil), args...),
	})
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

func TestDiscoverSDK(t *testing.T) {
	tests := []struct {
		name           string
		configuredHome string
		env            map[string]string
		existingDirs   map[string]bool
		want           string
	}{
		{
			name:           "prefers configured home over env vars",
			configuredHome: "/custom/sdk",
			env: map[string]string{
				"ANDROID_HOME":     "/env/android-home",
				"ANDROID_SDK_ROOT": "/env/sdk-root",
			},
			existingDirs: map[string]bool{
				"/custom/sdk":       true,
				"/env/android-home": true,
			},
			want: "/custom/sdk",
		},
		{
			name: "falls back to ANDROID_HOME when configured missing",
			env: map[string]string{
				"ANDROID_HOME":     "/env/android-home",
				"ANDROID_SDK_ROOT": "/env/sdk-root",
			},
			existingDirs: map[string]bool{
				"/env/android-home": true,
				"/env/sdk-root":     true,
			},
			want: "/env/android-home",
		},
		{
			name: "falls back to ANDROID_SDK_ROOT",
			env: map[string]string{
				"ANDROID_SDK_ROOT": "/env/sdk-root",
			},
			existingDirs: map[string]bool{
				"/env/sdk-root": true,
			},
			want: "/env/sdk-root",
		},
		{
			name: "discovers Linux home Android/Sdk",
			env: map[string]string{
				"HOME": "/home/alice",
			},
			existingDirs: map[string]bool{
				"/home/alice/Android/Sdk": true,
			},
			want: "/home/alice/Android/Sdk",
		},
		{
			name: "discovers macOS Library/Android/sdk",
			env: map[string]string{
				"HOME": "/Users/alice",
			},
			existingDirs: map[string]bool{
				"/Users/alice/Library/Android/sdk": true,
			},
			want: "/Users/alice/Library/Android/sdk",
		},
		{
			name: "discovers Windows LOCALAPPDATA Android Sdk",
			env: map[string]string{
				"LOCALAPPDATA": `C:\Users\alice\AppData\Local`,
			},
			existingDirs: map[string]bool{
				`C:\Users\alice\AppData\Local\Android\Sdk`: true,
			},
			want: `C:\Users\alice\AppData\Local\Android\Sdk`,
		},
		{
			name: "discovers Windows C:\\Android fallback",
			existingDirs: map[string]bool{
				`C:\Android`: true,
			},
			want: `C:\Android`,
		},
		{
			name: "discovers /usr/local/share/android-sdk fallback",
			existingDirs: map[string]bool{
				"/usr/local/share/android-sdk": true,
			},
			want: "/usr/local/share/android-sdk",
		},
		{
			name:         "returns empty when no SDK exists",
			existingDirs: map[string]bool{},
			want:         "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			envFn := func(k string) string { return tt.env[k] }
			statFn := func(p string) bool { return tt.existingDirs[p] }

			got := DiscoverSDK(tt.configuredHome, envFn, statFn)
			if got != tt.want {
				t.Fatalf("DiscoverSDK() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestProviderList(t *testing.T) {
	runner := &fakeRunner{
		lookPath: map[string]string{
			"adb":      "/sdk/platform-tools/adb",
			"emulator": "/sdk/emulator/emulator",
		},
		handlers: []func(string, []string) (domain.CommandResult, error, bool){
			func(name string, args []string) (domain.CommandResult, error, bool) {
				if strings.HasSuffix(name, "emulator") && len(args) == 1 && args[0] == "-list-avds" {
					return domain.CommandResult{Stdout: "Pixel_8_API_35\nPixel_7_API_34\n"}, nil, true
				}
				return domain.CommandResult{}, nil, false
			},
			func(name string, args []string) (domain.CommandResult, error, bool) {
				if strings.HasSuffix(name, "adb") && len(args) == 2 && args[0] == "devices" && args[1] == "-l" {
					out := strings.Join([]string{
						"List of devices attached",
						"emulator-5554          device product:sdk_gphone64_arm64 model:sdk_gphone64_arm64 device:emu64a transport_id:1",
						"",
					}, "\n")
					return domain.CommandResult{Stdout: out}, nil, true
				}
				return domain.CommandResult{}, nil, false
			},
			func(name string, args []string) (domain.CommandResult, error, bool) {
				if strings.HasSuffix(name, "adb") && len(args) == 5 && args[0] == "-s" && args[1] == "emulator-5554" && args[2] == "emu" && args[3] == "avd" && args[4] == "name" {
					return domain.CommandResult{Stdout: "Pixel_8_API_35\r\nOK\r\n"}, nil, true
				}
				return domain.CommandResult{}, nil, false
			},
		},
	}

	p := New(runner, Options{
		Env:  func(string) string { return "" },
		Stat: func(string) bool { return false },
	})

	if p.Platform() != domain.PlatformAndroid {
		t.Fatalf("Platform() = %q, want %q", p.Platform(), domain.PlatformAndroid)
	}

	devices, err := p.List(context.Background())
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(devices) != 2 {
		t.Fatalf("len(devices) = %d, want 2: %+v", len(devices), devices)
	}

	byName := map[string]domain.Device{}
	for _, d := range devices {
		byName[d.Name] = d
	}

	booted, ok := byName["Pixel_8_API_35"]
	if !ok {
		t.Fatalf("missing booted AVD Pixel_8_API_35 in %+v", devices)
	}
	if booted.ID != "emulator-5554" || booted.State != domain.StateBooted || booted.Platform != domain.PlatformAndroid {
		t.Fatalf("booted device = %+v, want ID=emulator-5554 State=booted Platform=android", booted)
	}

	shut, ok := byName["Pixel_7_API_34"]
	if !ok {
		t.Fatalf("missing shutdown AVD Pixel_7_API_34 in %+v", devices)
	}
	if shut.ID != "Pixel_7_API_34" || shut.State != domain.StateShutdown || shut.Platform != domain.PlatformAndroid {
		t.Fatalf("shutdown device = %+v, want ID=Pixel_7_API_34 State=shutdown Platform=android", shut)
	}
}

func TestProviderBootValidation(t *testing.T) {
	p := New(&fakeRunner{}, Options{
		Env:  func(string) string { return "" },
		Stat: func(string) bool { return false },
	})

	tests := []struct {
		name     string
		idOrName string
	}{
		{name: "empty id", idOrName: ""},
		{name: "whitespace only", idOrName: "   "},
		{name: "flag injection single dash", idOrName: "-avd"},
		{name: "flag injection double dash", idOrName: "--wipe-data"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := p.Boot(context.Background(), tt.idOrName)
			if !errors.Is(err, domain.ErrInvalidInput) {
				t.Fatalf("Boot(%q) error = %v, want ErrInvalidInput", tt.idOrName, err)
			}
		})
	}
}

func TestProviderBootAlreadyBootedIsIdempotent(t *testing.T) {
	starterCalled := false
	checks := 0
	runner := &fakeRunner{
		lookPath: map[string]string{
			"adb":      "/usr/bin/adb",
			"emulator": "/usr/bin/emulator",
		},
		handlers: []func(string, []string) (domain.CommandResult, error, bool){
			func(name string, args []string) (domain.CommandResult, error, bool) {
				if strings.HasSuffix(name, "adb") && strings.Join(args, " ") == "-s emulator-5554 shell getprop sys.boot_completed" {
					checks++
					if checks == 1 {
						return domain.CommandResult{Stdout: "0"}, nil, true
					}
					return domain.CommandResult{Stdout: "1\r\n"}, nil, true
				}
				if strings.HasSuffix(name, "emulator") && len(args) == 1 && args[0] == "-list-avds" {
					return domain.CommandResult{Stdout: "Pixel_8_API_35\n"}, nil, true
				}
				return domain.CommandResult{}, nil, false
			},
			func(name string, args []string) (domain.CommandResult, error, bool) {
				if strings.HasSuffix(name, "adb") && len(args) == 2 && args[0] == "devices" && args[1] == "-l" {
					return domain.CommandResult{Stdout: "List of devices attached\nemulator-5554 device model:Pixel_8\n"}, nil, true
				}
				return domain.CommandResult{}, nil, false
			},
			func(name string, args []string) (domain.CommandResult, error, bool) {
				if strings.HasSuffix(name, "adb") && len(args) == 5 && args[2] == "emu" && args[3] == "avd" {
					return domain.CommandResult{Stdout: "Pixel_8_API_35\nOK\n"}, nil, true
				}
				return domain.CommandResult{}, nil, false
			},
		},
	}

	p := New(runner, Options{
		PollInterval: time.Millisecond, Env: func(string) string { return "" },
		Stat: func(string) bool { return false },
		Starter: func(ctx context.Context, env []string, bin string, args ...string) error {
			starterCalled = true
			return nil
		},
	})

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	dev, err := p.Boot(ctx, "Pixel_8_API_35")
	if err != nil {
		t.Fatalf("Boot() error = %v", err)
	}
	if starterCalled {
		t.Fatal("Starter was called for an already booted AVD")
	}
	if dev.ID != "emulator-5554" || dev.State != domain.StateBooted {
		t.Fatalf("Boot() device = %+v, want emulator-5554 booted", dev)
	}
	if checks != 2 {
		t.Fatalf("got %d readiness checks, want 2", checks)
	}
}

func TestProviderBootLaunchesHeadlessAndPollsUntilBooted(t *testing.T) {
	var mu sync.Mutex
	adbPollCount := 0
	var startedBin string
	var startedArgs []string

	checks := 0
	runner := &fakeRunner{
		lookPath: map[string]string{
			"adb":      "/sdk/platform-tools/adb",
			"emulator": "/sdk/emulator/emulator",
		},
		handlers: []func(string, []string) (domain.CommandResult, error, bool){
			func(name string, args []string) (domain.CommandResult, error, bool) {
				if strings.HasSuffix(name, "adb") && strings.Join(args, " ") == "-s emulator-5554 shell getprop sys.boot_completed" {
					checks++
					if checks == 1 {
						return domain.CommandResult{Stdout: "0"}, nil, true
					}
					return domain.CommandResult{Stdout: "1\r\n"}, nil, true
				}
				if strings.HasSuffix(name, "emulator") && len(args) == 1 && args[0] == "-list-avds" {
					return domain.CommandResult{Stdout: "Pixel_8_API_35\n"}, nil, true
				}
				return domain.CommandResult{}, nil, false
			},
			func(name string, args []string) (domain.CommandResult, error, bool) {
				if strings.HasSuffix(name, "adb") && len(args) == 2 && args[0] == "devices" && args[1] == "-l" {
					mu.Lock()
					adbPollCount++
					n := adbPollCount
					mu.Unlock()
					// Call 1: initial List -> not booted.
					// Call 2: first poll -> offline.
					// Call 3: second poll -> booted.
					switch n {
					case 1:
						return domain.CommandResult{Stdout: "List of devices attached\n"}, nil, true
					case 2:
						return domain.CommandResult{Stdout: "List of devices attached\nemulator-5554 offline\n"}, nil, true
					default:
						return domain.CommandResult{Stdout: "List of devices attached\nemulator-5554 device model:Pixel_8\n"}, nil, true
					}
				}
				return domain.CommandResult{}, nil, false
			},
			func(name string, args []string) (domain.CommandResult, error, bool) {
				if strings.HasSuffix(name, "adb") && len(args) == 5 && args[2] == "emu" && args[3] == "avd" {
					return domain.CommandResult{Stdout: "Pixel_8_API_35\nOK\n"}, nil, true
				}
				return domain.CommandResult{}, nil, false
			},
		},
	}

	p := New(runner, Options{
		Env:          func(string) string { return "" },
		Stat:         func(string) bool { return false },
		PollInterval: time.Millisecond,
		Starter: func(ctx context.Context, env []string, bin string, args ...string) error {
			startedBin = bin
			startedArgs = append([]string(nil), args...)
			return nil
		},
	})

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	dev, err := p.Boot(ctx, "Pixel_8_API_35")
	if err != nil {
		t.Fatalf("Boot() error = %v", err)
	}
	if startedBin != "/sdk/emulator/emulator" {
		t.Fatalf("startedBin = %q, want /sdk/emulator/emulator", startedBin)
	}
	wantArgs := []string{"-avd", "Pixel_8_API_35", "-no-window", "-no-audio", "-no-boot-anim"}
	if strings.Join(startedArgs, " ") != strings.Join(wantArgs, " ") {
		t.Fatalf("startedArgs = %v, want %v", startedArgs, wantArgs)
	}
	if dev.ID != "emulator-5554" || dev.Name != "Pixel_8_API_35" || dev.State != domain.StateBooted {
		t.Fatalf("Boot() = %+v, want emulator-5554 Pixel_8_API_35 booted", dev)
	}
	if checks != 2 {
		t.Fatalf("got %d readiness checks, want 2", checks)
	}
}

func TestProviderBootContextCancelledDuringPoll(t *testing.T) {
	runner := &fakeRunner{
		lookPath: map[string]string{
			"adb":      "/sdk/platform-tools/adb",
			"emulator": "/sdk/emulator/emulator",
		},
		handlers: []func(string, []string) (domain.CommandResult, error, bool){
			func(name string, args []string) (domain.CommandResult, error, bool) {
				if strings.HasSuffix(name, "emulator") && len(args) == 1 && args[0] == "-list-avds" {
					return domain.CommandResult{Stdout: "Pixel_8_API_35\n"}, nil, true
				}
				return domain.CommandResult{}, nil, false
			},
			func(name string, args []string) (domain.CommandResult, error, bool) {
				if strings.HasSuffix(name, "adb") && len(args) == 2 && args[0] == "devices" && args[1] == "-l" {
					return domain.CommandResult{Stdout: "List of devices attached\n"}, nil, true
				}
				return domain.CommandResult{}, nil, false
			},
		},
	}

	p := New(runner, Options{
		Env:          func(string) string { return "" },
		Stat:         func(string) bool { return false },
		PollInterval: time.Millisecond,
		Starter:      func(context.Context, []string, string, ...string) error { return nil },
	})

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Millisecond)
	defer cancel()

	_, err := p.Boot(ctx, "Pixel_8_API_35")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Boot() error = %v, want context.DeadlineExceeded", err)
	}
}

func TestProviderInstallAndShutdown(t *testing.T) {
	runner := &fakeRunner{
		lookPath: map[string]string{
			"adb": "/usr/bin/adb",
		},
		handlers: []func(string, []string) (domain.CommandResult, error, bool){
			func(name string, args []string) (domain.CommandResult, error, bool) {
				if strings.HasSuffix(name, "adb") && len(args) == 5 && args[0] == "-s" && args[1] == "emulator-5554" && args[2] == "install" && args[3] == "-r" {
					if args[4] == "/tmp/bad.apk" {
						return domain.CommandResult{Stdout: "Failure [INSTALL_PARSE_FAILED_NOT_APK]\n"}, nil, true
					}
					return domain.CommandResult{Stdout: "Success\n"}, nil, true
				}
				return domain.CommandResult{}, nil, false
			},
			func(name string, args []string) (domain.CommandResult, error, bool) {
				if strings.HasSuffix(name, "adb") && len(args) == 4 && args[0] == "-s" && args[1] == "emulator-5554" && args[2] == "emu" && args[3] == "kill" {
					return domain.CommandResult{Stdout: "OK: killing emulator, bye bye\n"}, nil, true
				}
				return domain.CommandResult{}, nil, false
			},
		},
	}

	p := New(runner, Options{
		Env:  func(string) string { return "" },
		Stat: func(string) bool { return false },
	})

	if err := p.Install(context.Background(), "emulator-5554", "/tmp/app.apk"); err != nil {
		t.Fatalf("Install() unexpected error = %v", err)
	}
	if err := p.Install(context.Background(), "emulator-5554", "/tmp/bad.apk"); err == nil {
		t.Fatal("Install() expected error for adb Failure output, got nil")
	}
	if err := p.Install(context.Background(), "-bad", "/tmp/app.apk"); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("Install() flag injection error = %v, want ErrInvalidInput", err)
	}
	if err := p.Shutdown(context.Background(), "emulator-5554"); err != nil {
		t.Fatalf("Shutdown() unexpected error = %v", err)
	}
	if err := p.Shutdown(context.Background(), "-s"); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("Shutdown() flag injection error = %v, want ErrInvalidInput", err)
	}
}

func TestProviderDoctor(t *testing.T) {
	runner := &fakeRunner{
		lookPath: map[string]string{
			"adb":      "/usr/bin/adb",
			"emulator": "/usr/bin/emulator",
		},
	}

	p := New(runner, Options{
		Env:  func(string) string { return "" },
		Stat: func(string) bool { return false },
	})

	checks := p.Doctor(context.Background())
	byName := map[string]domain.DoctorCheck{}
	for _, c := range checks {
		byName[c.Name] = c
	}

	for _, tool := range []string{"adb", "emulator", "ffmpeg"} {
		if _, ok := byName[tool]; !ok {
			t.Fatalf("missing doctor check for %q in %+v", tool, checks)
		}
	}
	if !byName["adb"].OK || !byName["adb"].Required {
		t.Fatalf("adb check = %+v, want OK=true Required=true", byName["adb"])
	}
	if !byName["emulator"].OK || !byName["emulator"].Required {
		t.Fatalf("emulator check = %+v, want OK=true Required=true", byName["emulator"])
	}
	if byName["ffmpeg"].OK || byName["ffmpeg"].Required {
		t.Fatalf("ffmpeg check = %+v, want OK=false Required=false", byName["ffmpeg"])
	}
}
