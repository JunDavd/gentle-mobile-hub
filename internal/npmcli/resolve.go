// Package npmcli resolves npm commands without interpreting shell wrappers.
package npmcli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/JunDavd/gentle-mobile-hub/internal/domain"
)

type Resolver struct {
	Windows bool
}

func Host() Resolver { return Resolver{Windows: runtime.GOOS == "windows"} }

type Command struct {
	Path  string
	Entry string
}

func (c Command) Args(args []string) []string {
	if c.Entry == "" {
		return args
	}
	return append([]string{c.Entry}, args...)
}

// Resolve trusts the installed package's bin declaration, never the shim text.
func (r Resolver) Resolve(binary, tool string, lookPath func(string) (string, error)) (Command, error) {
	path, err := lookPath(binary)
	if err != nil {
		if !r.Windows || binary != tool || !errors.Is(err, exec.ErrNotFound) {
			return Command{}, err
		}
		path = gpuiShim(tool)
		if path == "" {
			return Command{}, err
		}
	}
	if !r.Windows || !strings.EqualFold(filepath.Ext(path), ".cmd") {
		return Command{Path: path}, nil
	}
	if !strings.EqualFold(filepath.Base(path), tool+".cmd") {
		return Command{}, fmt.Errorf("%w: unsupported npm shim %s", domain.ErrToolUnavailable, path)
	}

	dir := filepath.Dir(path)
	modules := filepath.Join(dir, "node_modules")
	if strings.EqualFold(filepath.Base(dir), ".bin") {
		modules = filepath.Dir(dir)
	}
	entry, err := entrypoint(filepath.Join(modules, tool), tool)
	if err != nil {
		return Command{}, fmt.Errorf("%w: %s: %w", domain.ErrToolUnavailable, tool, err)
	}

	// npm prefers a bundled Node alongside its shim over the one on PATH.
	node := filepath.Join(dir, "node.exe")
	if !regular(node) {
		node, err = lookPath("node.exe")
		if err != nil {
			return Command{}, fmt.Errorf("%w: node.exe: %w", domain.ErrToolUnavailable, err)
		}
	}
	return Command{Path: node, Entry: entry}, nil
}

func entrypoint(pkg, tool string) (string, error) {
	data, err := os.ReadFile(filepath.Join(pkg, "package.json"))
	if err != nil {
		return "", err
	}
	var manifest struct {
		Bin json.RawMessage `json:"bin"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return "", err
	}
	var bin string
	if err := json.Unmarshal(manifest.Bin, &bin); err != nil {
		var bins map[string]string
		if err := json.Unmarshal(manifest.Bin, &bins); err != nil {
			return "", err
		}
		bin = bins[tool]
	}
	if !filepath.IsLocal(bin) {
		return "", fmt.Errorf("invalid npm bin path %q", bin)
	}
	entry := filepath.Join(pkg, bin)
	switch strings.ToLower(filepath.Ext(entry)) {
	case ".js", ".mjs", ".cjs", "":
		if regular(entry) {
			return entry, nil
		}
	}
	return "", fmt.Errorf("missing or unsupported JavaScript entrypoint %s", entry)
}

func regular(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}
