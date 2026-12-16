package npmcli

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func installGPUI(t *testing.T, root, tool, version string) string {
	t.Helper()
	modules := filepath.Join(root, "gentle-shell-gpui", "toolchain", "devices", tool+"-"+version, "node_modules")
	for name, content := range map[string]string{
		".bin/" + tool + ".cmd": "not a shell script",
		tool + "/package.json":  `{"bin":"cli.mjs"}`,
		tool + "/cli.mjs":       "",
	} {
		path := filepath.Join(modules, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(modules, tool, "cli.mjs")
}

func TestGPUIDiscovery(t *testing.T) {
	for _, tt := range []struct{ tool, version string }{
		{"agent-device", "0.21.36"},
		{"expo-device-hub", "0.22.1"},
	} {
		t.Run(tt.tool, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("APPDATA", root)
			installGPUI(t, root, tt.tool, "0.9.9")
			installGPUI(t, root, tt.tool, "9.0.0-backup")
			entry := installGPUI(t, root, tt.tool, tt.version)
			cmd, err := (Resolver{Windows: true}).Resolve(tt.tool, tt.tool, func(name string) (string, error) {
				if name == "node.exe" {
					return "node.exe", nil
				}
				return "", exec.ErrNotFound
			})
			if err != nil || cmd != (Command{Path: "node.exe", Entry: entry}) {
				t.Fatalf("command = %+v, err = %v, want node running %s", cmd, err, entry)
			}
		})
	}
}

func TestGPUIRejectsWorkingDirectory(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	installGPUI(t, root, "agent-device", "1.0.0")
	for _, appdata := range []string{"", "."} {
		t.Setenv("APPDATA", appdata)
		cmd, err := (Resolver{Windows: true}).Resolve("agent-device", "agent-device", func(string) (string, error) {
			return "", exec.ErrNotFound
		})
		if err != exec.ErrNotFound || cmd != (Command{}) {
			t.Fatalf("APPDATA=%q: command = %+v, err = %v", appdata, cmd, err)
		}
	}
}

func TestGPUILookupBoundaries(t *testing.T) {
	const tool = "agent-device"
	root := t.TempDir()
	installGPUI(t, root, tool, "1.0.0")
	installGPUI(t, root, "other", "1.0.0")
	for _, tt := range []struct {
		name, binary, tool string
		windows            bool
		path               string
		err                error
	}{
		{"PATH wins", tool, tool, true, "native.exe", nil},
		{"explicit command", "custom", tool, true, "", exec.ErrNotFound},
		{"unknown tool", "other", "other", true, "", exec.ErrNotFound},
		{"Unix", tool, tool, false, "", exec.ErrNotFound},
		{"unsafe PATH", tool, tool, true, "", exec.ErrDot},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("APPDATA", root)
			cmd, err := (Resolver{Windows: tt.windows}).Resolve(tt.binary, tt.tool, func(name string) (string, error) {
				if name != tt.binary {
					t.Fatalf("unexpected lookup %q", name)
				}
				return tt.path, tt.err
			})
			if err != tt.err || cmd != (Command{Path: tt.path}) {
				t.Fatalf("command = %+v, err = %v", cmd, err)
			}
		})
	}
}
