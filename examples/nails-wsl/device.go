//go:build linux

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const adb = "/mnt/c/Android/platform-tools/adb.exe"
const avd = "test_login"
const pkg = "com.nailssi.app"
const port = "tcp:8081"

//go:embed windows.cjs
var windows string

var local = &http.Client{Transport: &http.Transport{}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func request(ctx context.Context, timeout time.Duration, endpoint, auth string, body []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	method := "GET"
	if body != nil {
		method = "POST"
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
	}
	resp, err := local.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 1<<20))
}
func (s *session) call(tool, key, value string, out any) error {
	args := map[string]string{"platform": "android"}
	if key != "" {
		args[key] = value
	}
	payload, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": args}})
	// Let boot finish on a stop request: we need its serial for cleanup.
	b, err := request(context.Background(), 230*time.Second, "http://"+s.host+":8787/mcp", s.auth, payload)
	if err != nil {
		return fmt.Errorf("%s: %w", tool, err)
	}
	var r struct {
		Result struct {
			IsError           bool
			StructuredContent json.RawMessage
		}
	}
	if json.Unmarshal(b, &r) != nil || r.Result.IsError || json.Unmarshal(r.Result.StructuredContent, out) != nil {
		return errors.New(tool + " failed; check the hub and device state")
	}
	return nil
}
func (s *session) check() error {
	data, err := os.ReadFile("apps/mobile/app.json")
	var app struct {
		Expo struct{ Android struct{ Package string } }
	}
	if err != nil || json.Unmarshal(data, &app) != nil || app.Expo.Android.Package != pkg {
		return errors.New("run from the Nails repository root")
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:8081")
	if err != nil {
		return errors.New("Metro port 8081 is busy")
	}
	ln.Close()
	route, err := output(s.ctx, "/usr/sbin/ip", "-4", "route", "show", "default")
	fields := strings.Fields(route)
	if err != nil || len(fields) < 3 || !net.ParseIP(fields[2]).IsPrivate() {
		return errors.New("private WSL gateway required")
	}
	s.host = fields[2]
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	s.auth, err = output(s.ctx, filepath.Join(home, ".local/bin/gentle-mobile-wsl"), "header", s.host)
	if err != nil || !strings.HasPrefix(s.auth, "Bearer ") {
		return errors.New("Windows hub launcher unavailable")
	}
	var list struct {
		Devices []struct{ Name, State string }
	}
	if err = s.call("device_list", "", "", &list); err != nil {
		return err
	}
	for _, d := range list.Devices {
		if d.Name == avd && d.State == "shutdown" {
			return nil
		}
	}
	return errors.New("test_login missing or already in use; refusing to take over")
}
func (s *session) boot() error {
	if err := s.until("Metro", 45*time.Second, func() bool {
		b, e := request(s.ctx, 2*time.Second, "http://127.0.0.1:8081/status", "", nil)
		return e == nil && string(b) == "packager-status:running"
	}); err != nil {
		return err
	}
	fmt.Println("Metro ready. Booting", avd)
	var result struct {
		Device     struct{ ID string }
		PreviewURL string
	}
	if err := s.call("device_boot", "device", avd, &result); err != nil {
		return errors.Join(err, s.reconcileBoot())
	}
	if !regexp.MustCompile(`^emulator-[0-9]+$`).MatchString(result.Device.ID) {
		return errors.Join(errors.New("invalid emulator serial"), s.reconcileBoot())
	}
	s.serial = result.Device.ID
	s.previewURL = result.PreviewURL
	return nil
}

// check confirmed that this dedicated AVD was stopped before our boot request.
func (s *session) reconcileBoot() error {
	var list struct {
		Devices []struct{ Name, ID, State string }
	}
	if err := s.call("device_list", "", "", &list); err != nil {
		return fmt.Errorf("inspect test_login manually: %w", err)
	}
	var serial string
	for _, d := range list.Devices {
		if d.Name != avd || d.State != "booted" {
			continue
		}
		if serial != "" || !regexp.MustCompile(`^emulator-[0-9]+$`).MatchString(d.ID) {
			return errors.New("ambiguous test_login identity; inspect manually")
		}
		serial = d.ID
	}
	if serial == "" {
		return errors.New("boot uncertain; check test_login for delayed startup")
	}
	s.serial = serial
	return s.shutdown()
}
func (s *session) connect() error {
	if err := s.ctx.Err(); err != nil {
		return err
	}
	if err := s.windows(s.ctx, "check"); err != nil {
		return fmt.Errorf("check agent-device for existing session: %w", err)
	}
	_, err := output(s.ctx, adb, "-s", s.serial, "reverse", "--no-rebind", port, port)
	if err != nil {
		return fmt.Errorf("adb reverse: %w", err)
	}
	return nil
}
func (s *session) preview() error {
	link := "exp+nails://expo-development-client/?url=" + url.QueryEscape("http://127.0.0.1:8081")
	out, err := output(s.ctx, adb, "-s", s.serial, "shell", "am", "start", "-W", "-a", "android.intent.action.VIEW", "-d", link, pkg)
	if err != nil || !strings.Contains(out, "Status: ok") {
		return errors.New("cannot launch Nails; check installed development build")
	}
	if err = s.until("Nails development client", 90*time.Second, func() bool {
		b, e := request(s.ctx, 3*time.Second, "http://127.0.0.1:8081/json/list", "", nil)
		var apps []struct{ AppID string }
		if e == nil && json.Unmarshal(b, &apps) == nil {
			for _, a := range apps {
				if a.AppID == pkg {
					return true
				}
			}
		}
		return false
	}); err != nil {
		return err
	}
	if !strings.HasPrefix(s.previewURL, "http://"+s.host+":3400/?token=") {
		return errors.New("unexpected Expo preview origin")
	}
	return s.acquirePreview()
}
func (s *session) acquirePreview() error {
	if err := s.ctx.Err(); err != nil {
		return err
	}
	// Let the bounded helper report the tab even if stop arrives during open.
	return errors.Join(s.windows(context.WithoutCancel(s.ctx), "preview"), s.ctx.Err())
}
func (s *session) windows(ctx context.Context, action string) error {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	hash := sha256.Sum256([]byte(s.serial))
	name := fmt.Sprintf("gmh-android-%x", hash[:16])
	cmd := exec.CommandContext(ctx, "node.exe", "-e", windows, action, name, s.serial, s.tab)
	cmd.Dir = "/mnt/c"
	if action == "preview" {
		cmd.Stdin = strings.NewReader(s.previewURL)
	}
	out, err := cmd.Output()
	if action == "preview" && regexp.MustCompile(`^[0-9]+$`).Match(bytes.TrimSpace(out)) {
		s.tab = strings.TrimSpace(string(out))
	}
	if err != nil {
		return fmt.Errorf("Windows %s failed: %w", action, err)
	}
	return nil
}
func (s *session) disconnect() error {
	err := s.windows(context.Background(), "close")
	_, reverse := output(context.Background(), adb, "-s", s.serial, "reverse", "--remove", port)
	return errors.Join(err, reverse)
}
func (s *session) shutdown() error {
	var result struct{ Shutdown bool }
	if err := s.call("device_shutdown", "deviceId", s.serial, &result); err != nil {
		return err
	}
	if !result.Shutdown {
		return errors.New("device shutdown not acknowledged")
	}
	return nil
}
