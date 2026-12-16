//go:build linux

// expo-session runs on the developer's WSL machine, never on the MCP server.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"github.com/JunDavd/gentle-mobile-hub/internal/expoproject"
	"github.com/JunDavd/gentle-mobile-hub/internal/wslhost"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const usage = `Usage: expo-session start [--project DIR] [--workspace ROOT] [--device AVD] [--port PORT] [--scheme SCHEME] [--package ID]
       expo-session stop
Start from a trusted Expo project or workspace. Defaults: current directory, only stopped AVD,
free Metro port, Expo dev-client scheme and Android package. Stop with Ctrl+C or expo-session stop.
For shared dependencies: start --workspace . --project apps/mobile (relative to workspace).`

func main() {
	if err := cli(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func cli(args []string) error {
	path := "/run/user/" + strconv.Itoa(os.Getuid()) + "/expo-session.sock"
	if len(args) == 0 || args[0] != "start" && len(args) != 1 {
		return errors.New(usage)
	}
	switch args[0] {
	case "--help":
		fmt.Println(usage)
		return nil
	case "stop":
		return stopSession(path)
	case "start":
	default:
		return errors.New(usage)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	s := &session{ctx: ctx}
	// Do not pass the hub bearer through to Expo config, Metro or Windows helpers.
	if token := os.Getenv("GENTLE_MOBILE_TOKEN"); token != "" {
		s.auth = "Bearer " + token
		if err := os.Unsetenv("GENTLE_MOBILE_TOKEN"); err != nil {
			return err
		}
	}
	flags := flag.NewFlagSet("start", flag.ContinueOnError)
	flags.StringVar(&s.workspace, "workspace", "", "trusted root for shared Expo CLI (requires --project)")
	flags.StringVar(&s.root, "project", ".", "trusted app or workspace; with --workspace, exact relative app directory")
	flags.StringVar(&s.avd, "device", "", "stopped Android AVD name")
	flags.IntVar(&s.port, "port", 0, "Metro port (0 for automatic)")
	flags.StringVar(&s.scheme, "scheme", "", "installed dev client scheme")
	flags.StringVar(&s.pkg, "package", "", "installed Android package override")
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return errors.New(usage)
	}
	var workspaceSet, projectSet bool
	flags.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "workspace":
			workspaceSet = true
		case "project":
			projectSet = true
		}
	})
	if workspaceSet && (s.workspace == "" || !projectSet || s.root == "") {
		return errors.New("--workspace requires a nonempty workspace and --project directory")
	}
	closeServer, err := control(path, cancel)
	if err != nil {
		return fmt.Errorf("session lock: %w", err)
	}
	defer closeServer()

	return run(steps{s.check, s.metro, s.boot, s.connect, s.preview, s.wait, s.disconnect, s.shutdown, s.stop})
}

// The socket lives in the user's private runtime directory. Never kill a PID read from disk.
func control(path string, cancel func()) (func(), error) {
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			cancel()
			c.Close()
		}
	}()
	return func() { ln.Close() }, nil
}
func stopSession(path string) error {
	c, err := net.DialTimeout("unix", path, time.Second)
	if err != nil {
		return err
	}
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, err = io.Copy(io.Discard, c)
	return err
}

type steps struct{ check, metro, boot, connect, preview, wait, disconnect, shutdown, stop func() error }

func run(s steps) (err error) {
	cleanup := func(f func() error) { err = errors.Join(err, f()) }
	if err = s.check(); err != nil {
		return err
	}
	if err = s.metro(); err != nil {
		return err
	}
	defer cleanup(s.stop)
	if err = s.boot(); err != nil {
		return err
	}
	defer cleanup(s.shutdown)
	if err = s.connect(); err != nil {
		return err
	}
	defer cleanup(s.disconnect)
	if err = s.preview(); err != nil {
		return err
	}
	return s.wait()
}

type session struct {
	workspace, root, scheme, pkg, avd string
	port                              int
	project                           expoproject.Project
	tools                             wslhost.Host
	tab                               string
	ctx                               context.Context
	host, auth, serial, previewURL    string
	cmd                               *exec.Cmd
	done                              chan struct{}
}

func (s *session) metro() error {
	s.cmd = exec.Command(s.project.CLI, "start", "--dev-client", "--localhost", "--port", strconv.Itoa(s.port), "--scheme", s.scheme)
	s.cmd.Dir = s.project.Dir
	s.cmd.Env = append(os.Environ(), "EXPO_NO_TELEMETRY=1", "EXPO_OFFLINE=1")
	s.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := s.cmd.Start(); err != nil {
		return fmt.Errorf("start Metro: %w", err)
	}
	s.done = make(chan struct{})
	go func() { s.cmd.Wait(); close(s.done) }()
	return nil
}
func (s *session) stop() error {
	select {
	case <-s.done:
		return nil
	default:
	}
	if err := syscall.Kill(-s.cmd.Process.Pid, syscall.SIGTERM); err != nil {
		return err
	}
	select {
	case <-s.done:
		return nil
	case <-time.After(10 * time.Second):
		return errors.New("Metro did not exit")
	}
}
func (s *session) wait() error {
	fmt.Println("Ready:", s.pkg, "on", s.serial, "Metro port", s.port, "— GPUI preview opened. Use expo-session stop to finish.")
	select {
	case <-s.ctx.Done():
		return nil
	case <-s.done:
		return errors.New("Metro exited unexpectedly")
	}
}
func (s *session) until(label string, limit time.Duration, ready func() bool) error {
	deadline := time.NewTimer(limit)
	defer deadline.Stop()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		if ready() {
			return nil
		}
		select {
		case <-s.ctx.Done():
			return s.ctx.Err()
		case <-s.done:
			return errors.New("Metro exited during " + label)
		case <-deadline.C:
			return errors.New("timeout: " + label)
		case <-tick.C:
		}
	}
}
func output(ctx context.Context, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = "/mnt/c"
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}
