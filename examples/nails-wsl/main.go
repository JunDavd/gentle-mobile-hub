//go:build linux

// nails-wsl runs on the developer's WSL machine, never on the MCP server.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const usage = "Usage: nails-wsl start | stop\nStart from the trusted Nails repository root. Stop with Ctrl+C or nails-wsl stop."

func main() {
	if err := cli(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func cli(args []string) error {
	path := "/run/user/" + strconv.Itoa(os.Getuid()) + "/nails-wsl.sock"
	if len(args) != 1 {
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
	closeServer, err := control(path, cancel)
	if err != nil {
		return fmt.Errorf("session lock: %w", err)
	}
	defer closeServer()
	s := &session{ctx: ctx}
	return run(steps{s.check, s.metro, s.boot, s.connect, s.preview, s.wait, s.disconnect, s.shutdown, s.stop})
}

// The socket lives in the user's private runtime directory. Never kill a PID read from disk.
func control(path string, cancel func()) (func(), error) {
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	go func() {
		c, err := ln.Accept()
		if err == nil {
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
	tab                            string
	ctx                            context.Context
	host, auth, serial, previewURL string
	cmd                            *exec.Cmd
	done                           chan struct{}
}

func (s *session) metro() error {
	expo, err := filepath.Abs("node_modules/.bin/expo")
	if err != nil {
		return err
	}
	s.cmd = exec.Command(expo, "start", "--dev-client", "--localhost", "--port", "8081")
	s.cmd.Dir = "apps/mobile"
	s.cmd.Env = append(os.Environ(), "EXPO_NO_TELEMETRY=1", "EXPO_OFFLINE=1", "EXPO_NO_DOTENV=1")
	s.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err = s.cmd.Start(); err != nil {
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
	fmt.Println("Ready: Nails on", s.serial, "— GPUI preview opened. Use nails-wsl stop to finish.")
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
