package expoproject

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDiscover(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a fixture CLI")
	}
	for _, tt := range []struct {
		name, sub, pkg, slug, failure string
	}{
		{"standalone", "", "org.example.app", "first", ""},
		{"hoisted", "apps/mobile", "io.demo_2.client", "second-app", ""},
		{"missing package", "", "", "demo", ""},
		{"unsafe package", "", "org.app;secret", "demo", "invalid Android package"},
		{"unsafe slug", "", "org.app", "demo:secret", "invalid Expo slug"},
		{"ambiguous", "", "org.app", "demo", "multiple Expo apps; specify the app directory"},
		{"CLI error", "", "org.app", "demo", "Expo config failed"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			write := func(path, data string) {
				t.Helper()
				if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(data), 0755); err != nil {
					t.Fatal(err)
				}
			}
			dir := filepath.Join(root, tt.sub)
			const manifest = `{"dependencies":{"expo":"*"}}`
			write(filepath.Join(dir, "package.json"), manifest)
			for _, skip := range []string{"node_modules", ".git", ".cache", "android", "ios", "build"} {
				write(filepath.Join(root, skip, "package.json"), manifest)
			}
			if tt.name == "ambiguous" {
				write(filepath.Join(root, "other/package.json"), manifest)
			}
			cli := filepath.Join(root, "node_modules/.bin/expo")
			t.Setenv("APP_DIR", dir)
			t.Setenv("CASE", tt.name)
			write(cli, `#!/bin/sh
[ "$PWD" = "$APP_DIR" ] && [ "$*" = 'config --type public --json' ] || exit 1
[ "$CASE" != 'CLI error' ] || { echo secret >&2; echo secret; exit 1; }
[ "$CASE" != 'missing package' ] || { echo '{"slug":"demo"}'; exit; }
echo '{"android":{"package":"`+tt.pkg+`"},"slug":"`+tt.slug+`"}'`)
			got, err := Discover(t.Context(), root)
			if tt.failure != "" {
				if err == nil || err.Error() != tt.failure || got != (Project{}) {
					t.Fatalf("got %+v, %v; want %s", got, err, tt.failure)
				}
			} else if err != nil || got != (Project{dir, cli, tt.pkg, "exp+" + tt.slug}) {
				t.Fatalf("got %+v, %v", got, err)
			}
		})
	}
}

func TestTrustedRootAndDisabledScheme(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "app")
	cli := filepath.Join(root, "node_modules/.bin/expo")
	for _, d := range []string{dir, filepath.Dir(cli)} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"dependencies":{"expo":"*"}}`), 0644); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
echo '{"slug":"sample","scheme":"custom","plugins":[["expo-dev-client",{"addGeneratedScheme":false}]]}'`
	if err := os.WriteFile(cli, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := Discover(t.Context(), dir); err == nil {
		t.Error("executed CLI above trusted directory")
	}
	got, err := Discover(t.Context(), root)
	if err != nil || got.Scheme != "custom" {
		t.Errorf("custom scheme: %+v %v", got, err)
	}
}

func TestSelectHoistedApp(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"apps/a", "apps/b", "node_modules/.bin"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0755); err != nil {
			t.Fatal(err)
		}
		if dir != "node_modules/.bin" {
			if err := os.WriteFile(filepath.Join(root, dir, "package.json"), []byte(`{"dependencies":{"expo":"*"}}`), 0644); err != nil {
				t.Fatal(err)
			}
		}
	}
	bin := filepath.Join(root, "node_modules/.bin/expo")
	if err := os.WriteFile(bin, []byte(`#!/bin/sh
[ "$PWD" = "$APP" ] || exit 1
echo '{"slug":"second","android":{"package":"io.example.second"}}'
`), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("APP", filepath.Join(root, "apps/b"))
	if _, err := Discover(t.Context(), root); err == nil {
		t.Fatal("ambiguous auto-selection")
	}
	got, err := Select(t.Context(), root, "apps/b")
	if err != nil || got != (Project{os.Getenv("APP"), bin, "io.example.second", "exp+second"}) {
		t.Fatalf("%+v %v", got, err)
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"..", "escape", outside, ""} {
		if _, err := Select(t.Context(), root, dir); err == nil {
			t.Fatalf("accepted %q", dir)
		}
	}
}
