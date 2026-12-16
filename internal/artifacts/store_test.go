package artifacts

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/JunDavd/gentle-mobile-hub/internal/domain"
)

func TestNewStoreValidation(t *testing.T) {
	t.Run("rejects non-positive maxBytes", func(t *testing.T) {
		for _, maxBytes := range []int64{0, -1, -1024} {
			_, err := NewStore(t.TempDir(), maxBytes)
			if !errors.Is(err, domain.ErrInvalidInput) {
				t.Fatalf("NewStore(maxBytes=%d) err = %v, want ErrInvalidInput", maxBytes, err)
			}
		}
	})

	t.Run("empty baseDir creates owned temp dir removed on Close", func(t *testing.T) {
		store, err := NewStore("", 1024)
		if err != nil {
			t.Fatalf("NewStore() unexpected error: %v", err)
		}
		dir := store.BaseDir()
		if dir == "" {
			t.Fatal("BaseDir() returned empty string")
		}
		if !strings.HasPrefix(filepath.Base(dir), "gentle-mobile-hub-artifacts-") {
			t.Fatalf("temp dir basename = %q, want prefix %q", filepath.Base(dir), "gentle-mobile-hub-artifacts-")
		}
		if _, err := os.Stat(dir); err != nil {
			t.Fatalf("expected temp dir %q to exist: %v", dir, err)
		}

		art, err := store.Save("sample.apk", strings.NewReader("payload"))
		if err != nil {
			t.Fatalf("Save() unexpected error: %v", err)
		}
		if _, err := os.Stat(art.Path); err != nil {
			t.Fatalf("expected staged file to exist: %v", err)
		}

		if err := store.Close(); err != nil {
			t.Fatalf("Close() unexpected error: %v", err)
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("expected owned temp dir %q to be removed on Close, stat err = %v", dir, err)
		}
		// Close must be idempotent.
		if err := store.Close(); err != nil {
			t.Fatalf("second Close() unexpected error: %v", err)
		}
	})
}

func TestStoreSaveExtensionsAndSanitization(t *testing.T) {
	tests := []struct {
		name         string
		filename     string
		wantBase     string
		wantExt      string
		wantErr      error
	}{
		{
			name:     "valid apk lowercase",
			filename: "app-release.apk",
			wantBase: "app-release.apk",
			wantExt:  ".apk",
		},
		{
			name:     "valid apk uppercase",
			filename: "APP.APK",
			wantBase: "APP.APK",
			wantExt:  ".apk",
		},
		{
			name:     "valid ipa mixed case",
			filename: "MyApp.IpA",
			wantBase: "MyApp.IpA",
			wantExt:  ".ipa",
		},
		{
			name:     "valid zip archive",
			filename: "Simulator.app.zip",
			wantBase: "Simulator.app.zip",
			wantExt:  ".zip",
		},
		{
			name:     "unix path traversal stripped",
			filename: "../../etc/evil.apk",
			wantBase: "evil.apk",
			wantExt:  ".apk",
		},
		{
			name:     "absolute unix path stripped",
			filename: "/var/tmp/nested/build.ipa",
			wantBase: "build.ipa",
			wantExt:  ".ipa",
		},
		{
			name:     "windows path traversal stripped",
			filename: `..\..\..\Users\attacker\payload.ZIP`,
			wantBase: "payload.ZIP",
			wantExt:  ".zip",
		},
		{
			name:     "unsupported exe extension",
			filename: "malware.exe",
			wantErr:  domain.ErrUnsupportedArtifact,
		},
		{
			name:     "unsupported shell script",
			filename: "install.sh",
			wantErr:  domain.ErrUnsupportedArtifact,
		},
		{
			name:     "missing extension",
			filename: "README",
			wantErr:  domain.ErrUnsupportedArtifact,
		},
		{
			name:     "empty filename",
			filename: "   ",
			wantErr:  domain.ErrInvalidInput,
		},
		{
			name:     "dotdot filename",
			filename: "..",
			wantErr:  domain.ErrInvalidInput,
		},
		{
			name:     "nul byte in filename",
			filename: "evil\x00.apk",
			wantErr:  domain.ErrInvalidInput,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			baseDir := t.TempDir()
			store, err := NewStore(baseDir, 4096)
			if err != nil {
				t.Fatalf("NewStore() error: %v", err)
			}
			defer store.Close()

			payload := []byte("binary-payload-content")
			art, err := store.Save(tt.filename, bytes.NewReader(payload))
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("Save(%q) err = %v, want %v", tt.filename, err, tt.wantErr)
				}
				entries, readErr := os.ReadDir(baseDir)
				if readErr != nil {
					t.Fatalf("ReadDir() error: %v", readErr)
				}
				if len(entries) != 0 {
					t.Fatalf("expected 0 leftover files on rejected Save, found %d", len(entries))
				}
				return
			}

			if err != nil {
				t.Fatalf("Save(%q) unexpected error: %v", tt.filename, err)
			}
			if !isValidHexID(art.ID) {
				t.Fatalf("art.ID = %q is not a valid lowercase hex ID", art.ID)
			}
			if art.Filename != tt.wantBase {
				t.Errorf("art.Filename = %q, want %q", art.Filename, tt.wantBase)
			}
			wantPath := filepath.Join(baseDir, art.ID+tt.wantExt)
			if art.Path != wantPath {
				t.Errorf("art.Path = %q, want %q", art.Path, wantPath)
			}
			if art.SizeBytes != int64(len(payload)) {
				t.Errorf("art.SizeBytes = %d, want %d", art.SizeBytes, len(payload))
			}
			if art.CreatedAt.IsZero() {
				t.Error("art.CreatedAt is zero")
			}

			gotBytes, err := os.ReadFile(art.Path)
			if err != nil {
				t.Fatalf("ReadFile(%q) error: %v", art.Path, err)
			}
			if !bytes.Equal(gotBytes, payload) {
				t.Errorf("stored content = %q, want %q", gotBytes, payload)
			}

			gotArt, err := store.Get(art.ID)
			if err != nil {
				t.Fatalf("Get(%q) error: %v", art.ID, err)
			}
			if gotArt.ID != art.ID || gotArt.Path != art.Path || gotArt.Filename != art.Filename || gotArt.SizeBytes != art.SizeBytes {
				t.Errorf("Get() returned %+v, want %+v", gotArt, art)
			}
		})
	}
}

func TestStoreSaveSizeLimitAndNilReader(t *testing.T) {
	baseDir := t.TempDir()
	const maxBytes = 16
	store, err := NewStore(baseDir, maxBytes)
	if err != nil {
		t.Fatalf("NewStore() error: %v", err)
	}
	defer store.Close()

	t.Run("nil reader rejected", func(t *testing.T) {
		_, err := store.Save("app.apk", nil)
		if !errors.Is(err, domain.ErrInvalidInput) {
			t.Fatalf("Save(nil) err = %v, want ErrInvalidInput", err)
		}
	})

	t.Run("exact maxBytes allowed", func(t *testing.T) {
		payload := bytes.Repeat([]byte("a"), maxBytes)
		art, err := store.Save("exact.apk", bytes.NewReader(payload))
		if err != nil {
			t.Fatalf("Save(exact) unexpected error: %v", err)
		}
		if art.SizeBytes != maxBytes {
			t.Errorf("SizeBytes = %d, want %d", art.SizeBytes, maxBytes)
		}
		if err := store.Delete(art.ID); err != nil {
			t.Fatalf("Delete() error: %v", err)
		}
	})

	t.Run("exceeding maxBytes fails and removes partial file", func(t *testing.T) {
		payload := bytes.Repeat([]byte("b"), maxBytes+1)
		_, err := store.Save("too-big.apk", bytes.NewReader(payload))
		if !errors.Is(err, domain.ErrArtifactTooLarge) {
			t.Fatalf("Save(maxBytes+1) err = %v, want ErrArtifactTooLarge", err)
		}
		entries, readErr := os.ReadDir(baseDir)
		if readErr != nil {
			t.Fatalf("ReadDir() error: %v", readErr)
		}
		if len(entries) != 0 {
			t.Fatalf("expected 0 leftover partial files, found %d", len(entries))
		}
	})
}

func TestStoreGetDeleteAndCloseLifecycle(t *testing.T) {
	baseDir := t.TempDir()
	store, err := NewStore(baseDir, 1024)
	if err != nil {
		t.Fatalf("NewStore() error: %v", err)
	}

	t.Run("invalid IDs rejected on Get and Delete", func(t *testing.T) {
		invalidIDs := []string{
			"",
			"../secret",
			"../../etc/passwd",
			"not-hex-chars!",
			"abcdef12345/evil",
			"ABCDEF0123456789",
		}
		for _, id := range invalidIDs {
			if _, err := store.Get(id); !errors.Is(err, domain.ErrInvalidInput) {
				t.Errorf("Get(%q) err = %v, want ErrInvalidInput", id, err)
			}
			if err := store.Delete(id); !errors.Is(err, domain.ErrInvalidInput) {
				t.Errorf("Delete(%q) err = %v, want ErrInvalidInput", id, err)
			}
		}
	})

	t.Run("missing valid hex ID returns ErrNotFound", func(t *testing.T) {
		missing := "0123456789abcdef0123456789abcdef"
		if _, err := store.Get(missing); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("Get(missing) err = %v, want ErrNotFound", err)
		}
		if err := store.Delete(missing); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("Delete(missing) err = %v, want ErrNotFound", err)
		}
	})

	t.Run("delete removes file and metadata", func(t *testing.T) {
		art, err := store.Save("demo.ipa", strings.NewReader("ipa-bytes"))
		if err != nil {
			t.Fatalf("Save() error: %v", err)
		}
		if err := store.Delete(art.ID); err != nil {
			t.Fatalf("Delete() error: %v", err)
		}
		if _, err := os.Stat(art.Path); !os.IsNotExist(err) {
			t.Errorf("expected artifact file %q to be deleted, stat err = %v", art.Path, err)
		}
		if _, err := store.Get(art.ID); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("Get() after Delete err = %v, want ErrNotFound", err)
		}
	})

	t.Run("Close cleans staged artifacts but preserves caller-owned baseDir", func(t *testing.T) {
		art1, err := store.Save("one.apk", strings.NewReader("1"))
		if err != nil {
			t.Fatalf("Save(one) error: %v", err)
		}
		art2, err := store.Save("two.zip", strings.NewReader("2"))
		if err != nil {
			t.Fatalf("Save(two) error: %v", err)
		}

		if err := store.Close(); err != nil {
			t.Fatalf("Close() error: %v", err)
		}

		for _, p := range []string{art1.Path, art2.Path} {
			if _, err := os.Stat(p); !os.IsNotExist(err) {
				t.Errorf("expected staged file %q removed on Close, stat err = %v", p, err)
			}
		}
		if _, err := os.Stat(baseDir); err != nil {
			t.Errorf("expected caller-owned baseDir %q to remain after Close: %v", baseDir, err)
		}
		if _, err := store.Get(art1.ID); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("Get() after Close err = %v, want ErrNotFound", err)
		}
		if _, err := store.Save("late.apk", strings.NewReader("late")); err == nil {
			t.Error("Save() after Close unexpectedly succeeded")
		}
		entries, err := os.ReadDir(baseDir)
		if err != nil {
			t.Fatalf("ReadDir() error: %v", err)
		}
		if len(entries) != 0 {
			t.Errorf("expected 0 files remaining in baseDir after Close, found %d", len(entries))
		}
	})
}

func TestStoreConcurrency(t *testing.T) {
	baseDir := t.TempDir()
	store, err := NewStore(baseDir, 4096)
	if err != nil {
		t.Fatalf("NewStore() error: %v", err)
	}

	const workers = 16
	var wg sync.WaitGroup
	errCh := make(chan error, workers*3)

	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			payload := fmt.Sprintf("worker-%d-artifact-data", idx)
			art, err := store.Save(fmt.Sprintf("app-%d.apk", idx), strings.NewReader(payload))
			if err != nil {
				errCh <- fmt.Errorf("worker %d save: %w", idx, err)
				return
			}
			got, err := store.Get(art.ID)
			if err != nil {
				errCh <- fmt.Errorf("worker %d get: %w", idx, err)
				return
			}
			data, err := os.ReadFile(got.Path)
			if err != nil {
				errCh <- fmt.Errorf("worker %d read: %w", idx, err)
				return
			}
			if string(data) != payload {
				errCh <- fmt.Errorf("worker %d data = %q, want %q", idx, string(data), payload)
				return
			}
			if idx%2 == 0 {
				if err := store.Delete(art.ID); err != nil {
					errCh <- fmt.Errorf("worker %d delete: %w", idx, err)
				}
			}
		}(i)
	}

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Error(err)
	}

	if err := store.Close(); err != nil {
		t.Fatalf("Close() error: %v", err)
	}
	entries, err := os.ReadDir(baseDir)
	if err != nil {
		t.Fatalf("ReadDir() error: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected 0 leftover files after Close, found %d", len(entries))
	}
}

func isValidHexID(id string) bool {
	if len(id) == 0 || len(id)%2 != 0 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}
