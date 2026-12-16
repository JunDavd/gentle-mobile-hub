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
	var cli string
	for parent := dir; ; parent = filepath.Dir(parent) {
		cli, err = exec.LookPath(filepath.Join(parent, "node_modules/.bin/expo"))
		if err == nil {
			break
		}
		if parent == filepath.Dir(parent) {
			return Project{}, errors.New("local Expo CLI not found; install project dependencies")
		}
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
		Android struct{ Package string }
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
	return Project{dir, cli, config.Android.Package, "exp+" + config.Slug}, nil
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
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var manifest struct {
			Dependencies, DevDependencies map[string]string
		}
		if json.Unmarshal(data, &manifest) != nil || (manifest.Dependencies["expo"] == "" && manifest.DevDependencies["expo"] == "") {
			return nil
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
