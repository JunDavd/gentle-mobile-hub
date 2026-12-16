// Package expoproject discovers Android development clients in trusted Expo workspaces.
package expoproject

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// Project.Package is empty when the caller must supply an Android package override.
type Project struct{ Dir, CLI, Package, Scheme string }

var (
	androidID = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z][A-Za-z0-9_]*)+$`)
	safeSlug  = regexp.MustCompile(`^[A-Za-z0-9.-]+$`)
)

// Discover executes the local Expo CLI, which may evaluate project config code.
func Discover(ctx context.Context, start string) (Project, error) {
	root, err := filepath.Abs(start)
	if err != nil {
		return Project{}, err
	}
	dir, err := appDir(ctx, root)
	if err != nil {
		return Project{}, err
	}
	return configure(ctx, root, dir)
}

// Select resolves an exact app relative to an explicitly trusted workspace.
func Select(ctx context.Context, workspace, app string) (Project, error) {
	if workspace == "" || !filepath.IsLocal(app) {
		return Project{}, errors.New("expected a workspace and a relative app directory")
	}
	root, err := filepath.Abs(workspace)
	if err != nil {
		return Project{}, err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return Project{}, err
	}
	dir, err := filepath.EvalSymlinks(filepath.Join(root, app))
	if err != nil {
		return Project{}, err
	}
	rel, err := filepath.Rel(root, dir)
	if err != nil || !filepath.IsLocal(rel) {
		return Project{}, errors.New("app outside trusted workspace")
	}
	manifest := filepath.Join(dir, "package.json")
	info, err := os.Lstat(manifest)
	if err != nil || !info.Mode().IsRegular() {
		return Project{}, errors.New("expected a regular app package.json")
	}
	ok, err := declaresExpo(manifest)
	if err != nil {
		return Project{}, err
	}
	if !ok {
		return Project{}, errors.New("selected directory is not an Expo app")
	}
	return configure(ctx, root, dir)
}

func declaresExpo(path string) (bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	var manifest struct {
		Dependencies, DevDependencies map[string]string
	}
	return json.Unmarshal(data, &manifest) == nil &&
		(manifest.Dependencies["expo"] != "" || manifest.DevDependencies["expo"] != ""), nil
}

func configure(ctx context.Context, root, dir string) (Project, error) {
	var cli string
	var err error
	for parent := dir; ; parent = filepath.Dir(parent) {
		cli, err = exec.LookPath(filepath.Join(parent, "node_modules/.bin/expo"))
		if err == nil {
			break
		}
		if parent == root || parent == filepath.Dir(parent) {
			return Project{}, errors.New("local Expo CLI not found; install project dependencies")
		}
	}
	resolved, err := filepath.EvalSymlinks(cli)
	if err != nil {
		return Project{}, err
	}
	boundary, err := filepath.EvalSymlinks(root)
	if err != nil {
		return Project{}, err
	}
	rel, err := filepath.Rel(boundary, resolved)
	if err != nil || !filepath.IsLocal(rel) {
		return Project{}, errors.New("Expo CLI outside trusted workspace")
	}
	cmd := exec.CommandContext(ctx, cli, "config", "--type", "public", "--json")
	cmd.Dir = dir
	output, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return Project{}, ctx.Err()
		}
		return Project{}, errors.New("Expo config failed")
	}
	var config struct {
		Android struct {
			Package string
			Scheme  any
		}
		Scheme  any
		Plugins []any
		Slug    string
	}
	if json.Unmarshal(output, &config) != nil {
		return Project{}, errors.New("invalid Expo config JSON")
	}
	if config.Android.Package != "" && !androidID.MatchString(config.Android.Package) {
		return Project{}, errors.New("invalid Android package")
	}
	if !safeSlug.MatchString(config.Slug) {
		return Project{}, errors.New("invalid Expo slug")
	}
	scheme := "exp+" + config.Slug
	for _, plugin := range config.Plugins {
		pair, ok := plugin.([]any)
		if !ok || len(pair) < 2 || pair[0] != "expo-dev-client" {
			continue
		}
		options, _ := pair[1].(map[string]any)
		if options["addGeneratedScheme"] == false {
			// An empty scheme signals that the caller must supply --scheme.
			scheme = ""
			for _, raw := range []any{config.Android.Scheme, config.Scheme} {
				if list, ok := raw.([]any); ok && len(list) > 0 {
					raw = list[0]
				}
				if value, ok := raw.(string); ok && regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.-]*$`).MatchString(value) {
					scheme = value
					break
				}
			}
		}
	}
	return Project{dir, cli, config.Android.Package, scheme}, nil
}

func appDir(ctx context.Context, root string) (string, error) {
	var app string
	remaining := 20000
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		remaining--
		if remaining < 0 {
			return errors.New("Expo search limit exceeded; specify the app directory")
		}
		if entry.IsDir() && path != root {
			switch entry.Name() {
			case "node_modules", "android", "ios", "build", "dist", "coverage", "cache":
				return fs.SkipDir
			}
			if strings.HasPrefix(entry.Name(), ".") {
				return fs.SkipDir
			}
		}
		if entry.Name() != "package.json" || !entry.Type().IsRegular() {
			return nil
		}
		ok, err := declaresExpo(path)
		if err != nil || !ok {
			return err
		}
		if app != "" {
			return errors.New("multiple Expo apps; specify the app directory")
		}
		app = filepath.Dir(path)
		return nil
	})
	if err == nil && app == "" {
		err = errors.New("no Expo app found")
	}
	return app, err
}
