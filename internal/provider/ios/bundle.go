package ios

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/JunDavd/gentle-mobile-hub/internal/domain"
)

const (
	maxBundleBytes   = 2 << 30
	maxBundleEntries = 50000
)

// A simulator build is a .app, not an IPA signed for physical hardware.
// plutil reads binary as well as XML property lists. simctl is the final
// authority on compatibility with the selected simulator runtime.
func (p *Provider) installBundle(ctx context.Context, deviceID, artifact string) error {
	errBundle := errors.Join(domain.ErrSimulatorBundle, domain.ErrUnsupportedArtifact)
	artifact = strings.TrimRight(artifact, string(filepath.Separator)+"/")
	bundle := artifact
	switch strings.ToLower(filepath.Ext(artifact)) {
	case ".app":
	case ".zip":
		dir, err := os.MkdirTemp("", "gentle-mobile-ios-*")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		bundle, err = extractBundle(ctx, artifact, dir)
		if errors.Is(err, domain.ErrUnsupportedArtifact) {
			return errBundle
		}
		if err != nil {
			return err
		}
	default:
		return errBundle
	}
	result, err := p.runner.Run(ctx, "/usr/bin/plutil", "-extract", "CFBundleSupportedPlatforms.0", "raw", "-o", "-", "--", filepath.Join(bundle, "Info.plist"))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil || strings.TrimSpace(result.Stdout) != "iPhoneSimulator" {
		return errBundle
	}
	result, err = p.runner.Run(ctx, "xcrun", "simctl", "install", deviceID, bundle)
	if err != nil {
		detail := strings.ReplaceAll(strings.TrimSpace(result.Stderr), bundle, "<bundle>")
		return fmt.Errorf("xcrun simctl install on %q: %w (stderr: %s)", deviceID, err, detail)
	}
	return nil
}

// Extract only a single top-level application. No other process supplies
// paths inside this private directory; never materialize links or devices.
func extractBundle(ctx context.Context, archive, dir string) (string, error) {
	z, err := zip.OpenReader(archive)
	if err != nil {
		return "", domain.ErrUnsupportedArtifact
	}
	defer z.Close()
	if len(z.File) > maxBundleEntries {
		return "", domain.ErrArtifactTooLarge
	}
	var root string
	var total uint64
	for _, f := range z.File {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		name := strings.TrimSuffix(f.Name, "/")
		top, _, _ := strings.Cut(name, "/")
		if !fs.ValidPath(name) || strings.ContainsAny(name, `\:`) || !strings.HasSuffix(top, ".app") || (root != "" && root != top) {
			return "", domain.ErrUnsupportedArtifact
		}
		root = top
		if f.Mode().IsDir() {
			continue
		}
		if !f.Mode().IsRegular() || name == root {
			return "", domain.ErrUnsupportedArtifact
		}
		if f.UncompressedSize64 > maxBundleBytes-total {
			return "", domain.ErrArtifactTooLarge
		}
		total += f.UncompressedSize64
		if err := writeEntry(ctx, f, filepath.Join(dir, filepath.FromSlash(name))); err != nil {
			return "", err
		}
	}
	if root == "" {
		return "", domain.ErrUnsupportedArtifact
	}
	return filepath.Join(dir, root), nil
}

func writeEntry(ctx context.Context, f *zip.File, path string) error {
	in, err := f.Open()
	if err != nil {
		return domain.ErrUnsupportedArtifact
	}
	defer in.Close()
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return domain.ErrUnsupportedArtifact
	}
	out, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600|f.Mode()&0100)
	if err != nil {
		return domain.ErrUnsupportedArtifact
	}
	defer out.Close()
	// Include an EOF read for ZIP checksum verification and check cancellation
	// between chunks even for highly compressed files.
	r := io.LimitReader(in, int64(f.UncompressedSize64)+1)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		_, err := io.CopyN(out, r, 1<<20)
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return domain.ErrUnsupportedArtifact
		}
	}
}
