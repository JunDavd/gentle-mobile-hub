package ios

import (
	"archive/zip"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JunDavd/gentle-mobile-hub/internal/domain"
)

func TestInstallSimulatorBundle(t *testing.T) {
	for _, tt := range []struct {
		name, extra, platform string
		ok                    bool
	}{
		{"simulator", "", "iPhoneSimulator", true}, {"physical", "", "iPhoneOS", false}, {"ipa", "", "iPhoneSimulator", false},
		{"traversal", "../outside", "iPhoneSimulator", false}, {"link", "App.app/link", "iPhoneSimulator", false}, {"multiple", "Other.app/Info.plist", "iPhoneSimulator", false}, {"duplicate", "App.app/Info.plist", "iPhoneSimulator", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("TMPDIR", dir)
			archive := filepath.Join(dir, "build.zip")
			if tt.name == "ipa" {
				archive += ".ipa"
			}
			f, err := os.Create(archive)
			if err != nil {
				t.Fatal(err)
			}
			w := zip.NewWriter(f)
			for _, n := range []string{"App.app/Info.plist", "App.app/App", tt.extra} {
				if n == "" {
					continue
				}
				h := &zip.FileHeader{Name: n}
				h.SetMode(0755)
				if n == "App.app/link" {
					h.SetMode(os.ModeSymlink | 0777)
				}
				file, err := w.CreateHeader(h)
				if err != nil {
					t.Fatal(err)
				}
				if _, err = file.Write([]byte("test")); err != nil {
					t.Fatal(err)
				}
			}
			if err = w.Close(); err != nil {
				t.Fatal(err)
			}
			if err = f.Close(); err != nil {
				t.Fatal(err)
			}
			installed := ""
			runner := &fakeRunner{handlers: []func(string, []string) (domain.CommandResult, error, bool){func(name string, args []string) (domain.CommandResult, error, bool) {
				if name == "/usr/bin/plutil" && strings.Join(args[:4], " ") == "-extract CFBundleSupportedPlatforms.0 raw -o" {
					return domain.CommandResult{Stdout: tt.platform}, nil, true
				}
				if name == "xcrun" && len(args) == 4 && strings.Join(args[:3], " ") == "simctl install ID" {
					installed = args[3]
					info, e := os.Stat(filepath.Join(installed, "App"))
					if e != nil || info.Mode()&0100 == 0 {
						t.Error("missing executable")
					}
					return domain.CommandResult{}, nil, true
				}
				return domain.CommandResult{}, nil, false
			}}}
			err = New(runner, Options{GOOS: "darwin"}).Install(context.Background(), "ID", archive)
			if tt.ok {
				if err != nil || filepath.Base(installed) != "App.app" {
					t.Fatalf("install: %v %s", err, installed)
				}
			} else if !errors.Is(err, domain.ErrUnsupportedArtifact) || installed != "" {
				t.Fatalf("invalid bundle: err=%v installed=%q", err, installed)
			}
			if entries, e := os.ReadDir(dir); e != nil || len(entries) != 1 {
				t.Errorf("leftovers: %v %v", entries, e)
			}
		})
	}
}

func TestDirectAppDirectoryInstall(t *testing.T) {
	bundle := filepath.Join(t.TempDir(), "Example.app")
	for _, suffix := range []string{"/", ""} {
		t.Run("suffix="+suffix, func(t *testing.T) {
			runner := &fakeRunner{handlers: []func(string, []string) (domain.CommandResult, error, bool){func(name string, args []string) (domain.CommandResult, error, bool) {
				if name == "/usr/bin/plutil" && args[len(args)-1] == filepath.Join(bundle, "Info.plist") {
					return domain.CommandResult{Stdout: "iPhoneSimulator"}, nil, true
				}
				if name == "xcrun" && strings.Join(args, " ") == "simctl install UDID-1 "+bundle {
					return domain.CommandResult{Stderr: "Insufficient disk space: " + bundle}, errors.New("exit status 1"), true
				}
				t.Fatalf("unexpected invocation %q %q", name, args)
				return domain.CommandResult{}, nil, false
			}}}
			err := New(runner, Options{GOOS: "darwin"}).Install(t.Context(), "UDID-1", bundle+suffix)
			if err == nil || err.Error() != `xcrun simctl install on "UDID-1": exit status 1 (stderr: Insufficient disk space: <bundle>)` {
				t.Fatalf("unexpected diagnostic: %v", err)
			}
		})
	}
}
