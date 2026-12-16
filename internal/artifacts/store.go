package artifacts

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/JunDavd/gentle-mobile-hub/internal/domain"
)

const idByteLength = 16 // 32 lowercase hex characters

var _ domain.ArtifactStore = (*Store)(nil)

// Store implements domain.ArtifactStore backed by a sandboxed directory on disk.
type Store struct {
	mu       sync.RWMutex
	baseDir  string
	ownedDir bool
	maxBytes int64
	closed   bool
	items    map[string]domain.Artifact
}

// NewStore creates a new artifact store rooted at baseDir.
// If baseDir is empty, a dedicated temporary directory is created and owned by the store.
func NewStore(baseDir string, maxBytes int64) (*Store, error) {
	if maxBytes <= 0 {
		return nil, fmt.Errorf("%w: maxBytes must be positive, got %d", domain.ErrInvalidInput, maxBytes)
	}

	trimmedDir := strings.TrimSpace(baseDir)
	owned := false
	if trimmedDir == "" {
		dir, err := os.MkdirTemp("", "gentle-mobile-hub-artifacts-*")
		if err != nil {
			return nil, fmt.Errorf("create artifact temp directory: %w", err)
		}
		trimmedDir = dir
		owned = true
	} else {
		trimmedDir = filepath.Clean(trimmedDir)
		if err := os.MkdirAll(trimmedDir, 0o700); err != nil {
			return nil, fmt.Errorf("create artifact directory: %w", err)
		}
	}

	return &Store{
		baseDir:  trimmedDir,
		ownedDir: owned,
		maxBytes: maxBytes,
		items:    make(map[string]domain.Artifact),
	}, nil
}

// BaseDir returns the directory where staged artifacts are stored.
func (s *Store) BaseDir() string {
	return s.baseDir
}

// MaxBytes returns the maximum allowed artifact size in bytes.
func (s *Store) MaxBytes() int64 {
	return s.maxBytes
}

// Save validates, streams, and stores an uploaded artifact under a random hex ID.
func (s *Store) Save(filename string, r io.Reader) (domain.Artifact, error) {
	if r == nil {
		return domain.Artifact{}, fmt.Errorf("%w: artifact reader is nil", domain.ErrInvalidInput)
	}

	base, ext, err := sanitizeFilename(filename)
	if err != nil {
		return domain.Artifact{}, err
	}

	s.mu.RLock()
	if s.closed {
		s.mu.RUnlock()
		return domain.Artifact{}, fmt.Errorf("%w: artifact store is closed", domain.ErrInvalidInput)
	}
	s.mu.RUnlock()

	id, err := generateID()
	if err != nil {
		return domain.Artifact{}, fmt.Errorf("generate artifact id: %w", err)
	}

	dstPath := filepath.Join(s.baseDir, id+ext)
	f, err := os.OpenFile(dstPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return domain.Artifact{}, fmt.Errorf("create artifact file: %w", err)
	}

	written, copyErr := io.Copy(f, io.LimitReader(r, s.maxBytes+1))
	closeErr := f.Close()
	if copyErr != nil {
		_ = os.Remove(dstPath)
		return domain.Artifact{}, copyErr
	}
	if closeErr != nil {
		_ = os.Remove(dstPath)
		return domain.Artifact{}, fmt.Errorf("close artifact file: %w", closeErr)
	}
	if written > s.maxBytes {
		_ = os.Remove(dstPath)
		return domain.Artifact{}, fmt.Errorf("%w: limit is %d bytes", domain.ErrArtifactTooLarge, s.maxBytes)
	}

	art := domain.Artifact{
		ID:        id,
		Filename:  base,
		Path:      dstPath,
		SizeBytes: written,
		CreatedAt: time.Now().UTC(),
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		_ = os.Remove(dstPath)
		return domain.Artifact{}, fmt.Errorf("%w: artifact store is closed", domain.ErrInvalidInput)
	}
	s.items[id] = art
	s.mu.Unlock()

	return art, nil
}

// Get returns metadata for a staged artifact by lowercase hex ID.
func (s *Store) Get(id string) (domain.Artifact, error) {
	if !validHexID(id) {
		return domain.Artifact{}, fmt.Errorf("%w: invalid artifact id", domain.ErrInvalidInput)
	}

	s.mu.RLock()
	art, ok := s.items[id]
	s.mu.RUnlock()
	if !ok {
		return domain.Artifact{}, fmt.Errorf("%w: artifact %s", domain.ErrNotFound, id)
	}
	return art, nil
}

// Delete removes a staged artifact's file and metadata.
func (s *Store) Delete(id string) error {
	if !validHexID(id) {
		return fmt.Errorf("%w: invalid artifact id", domain.ErrInvalidInput)
	}

	s.mu.Lock()
	art, ok := s.items[id]
	if ok {
		delete(s.items, id)
	}
	s.mu.Unlock()

	if !ok {
		return fmt.Errorf("%w: artifact %s", domain.ErrNotFound, id)
	}
	if err := os.Remove(art.Path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove artifact file: %w", err)
	}
	return nil
}

// Close removes all staged artifacts and the managed directory if owned by the store.
func (s *Store) Close() error {
	s.mu.Lock()
	s.closed = true
	paths := make([]string, 0, len(s.items))
	for _, art := range s.items {
		paths = append(paths, art.Path)
	}
	clear(s.items)
	owned := s.ownedDir
	baseDir := s.baseDir
	s.mu.Unlock()

	var errs []error
	for _, p := range paths {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			errs = append(errs, err)
		}
	}
	if owned && baseDir != "" {
		if err := os.RemoveAll(baseDir); err != nil && !os.IsNotExist(err) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func sanitizeFilename(raw string) (string, string, error) {
	if strings.ContainsRune(raw, '\x00') {
		return "", "", fmt.Errorf("%w: filename contains NUL byte", domain.ErrInvalidInput)
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", fmt.Errorf("%w: filename is required", domain.ErrInvalidInput)
	}

	// Normalize Windows separators so cross-platform paths never smuggle directories on Unix.
	normalized := strings.ReplaceAll(trimmed, "\\", "/")
	base := filepath.Base(normalized)
	if base == "" || base == "." || base == ".." || base == "/" {
		return "", "", fmt.Errorf("%w: invalid filename", domain.ErrInvalidInput)
	}

	ext := strings.ToLower(filepath.Ext(base))
	switch ext {
	case ".apk", ".ipa", ".zip":
		return base, ext, nil
	default:
		return "", "", fmt.Errorf("%w: %q (allowed: .apk, .ipa, .zip)", domain.ErrUnsupportedArtifact, ext)
	}
}

func generateID() (string, error) {
	var raw [idByteLength]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

func validHexID(id string) bool {
	if len(id) == 0 || len(id) > 64 || len(id)%2 != 0 {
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
