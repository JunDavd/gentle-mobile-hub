//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestSession(t *testing.T) {
	for _, tt := range []struct {
		fail string
		want []string
	}{
		{"", []string{"check", "metro", "boot", "connect", "preview", "wait", "disconnect", "shutdown", "stop"}},
		{"check", []string{"check"}},
		{"boot", []string{"check", "metro", "boot", "stop"}},
		{"connect", []string{"check", "metro", "boot", "connect", "shutdown", "stop"}},
		{"preview", []string{"check", "metro", "boot", "connect", "preview", "disconnect", "shutdown", "stop"}},
		{"disconnect", []string{"check", "metro", "boot", "connect", "preview", "wait", "disconnect", "shutdown", "stop"}},
	} {
		t.Run("failure-"+tt.fail, func(t *testing.T) {
			var got []string
			op := func(name string) func() error {
				return func() error {
					got = append(got, name)
					if name == tt.fail {
						return errors.New(name)
					}
					return nil
				}
			}
			err := run(steps{op("check"), op("metro"), op("boot"), op("connect"), op("preview"), op("wait"), op("disconnect"), op("shutdown"), op("stop")})
			if (err != nil) != (tt.fail != "") || !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("events %v, err %v", got, err)
			}
		})
	}
}

func TestLocalControl(t *testing.T) {
	path := t.TempDir() + "/control"
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	closeServer, err := control(path, cancel)
	if err != nil {
		t.Fatal(err)
	}
	defer closeServer()
	if _, err := control(path, cancel); err == nil {
		t.Fatal("second session accepted")
	}
	if err := stopSession(path); err != nil {
		t.Fatal(err)
	}
	if ctx.Err() == nil {
		t.Fatal("no cancellation")
	}
}

func TestBootResponseLost(t *testing.T) {
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.URL.Path)
		if len(calls) == 1 {
			fmt.Fprint(w, `{"result":{"structuredContent":{"devices":[{"name":"sample_avd","state":"booted","id":"emulator-5678"}]}}}`)
			return
		}
		body := make([]byte, r.ContentLength)
		r.Body.Read(body)
		if !strings.Contains(string(body), "device_shutdown") || !strings.Contains(string(body), "emulator-5678") {
			t.Error("wrong device")
		}
		fmt.Fprint(w, `{"result":{"structuredContent":{"shutdown":true}}}`)
	}))
	defer srv.Close()
	prev := local
	defer func() { local = prev }()
	local = srv.Client()
	local.Transport = reroute{local.Transport, srv.Listener.Addr().String()}
	s := session{host: "localhost", avd: "sample_avd"}
	if err := s.reconcileBoot(); err != nil || len(calls) != 2 {
		t.Fatalf("calls %v err %v", calls, err)
	}
}

type reroute struct {
	http.RoundTripper
	addr string
}

func (r reroute) RoundTrip(req *http.Request) (*http.Response, error) {
	req.URL.Host = r.addr
	return r.RoundTripper.RoundTrip(req)
}

func TestPreviewOrder(t *testing.T) {
	for _, order := range []string{"cli-first", "browser-first"} {
		t.Run(order, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "Programs/Gentle Shell")
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
			fake := `#!/bin/sh
if [ "$ORDER" = cli-first ]; then
 (sleep 0.2; curl -fsS -o /dev/null "$3") </dev/null >/dev/null 2>&1 &
else
 curl -fsS -o /dev/null "$3" || exit 1
fi
echo '{"ok":{"tab":"7"}}'
`
			if err := os.WriteFile(filepath.Join(dir, "gentle-shell-gpui.exe"), []byte(fake), 0700); err != nil {
				t.Fatal(err)
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `["emulator-5554"]`) }))
			defer srv.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "node", "-e", windows, "preview", "test", "emulator-5554")
			cmd.Stdin = strings.NewReader(srv.URL + "/?token=fake")
			cmd.Env = append(os.Environ(), "LOCALAPPDATA="+root, "ORDER="+order)
			if out, err := cmd.CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != "7" {
				t.Fatalf("%s %v", out, err)
			}
		})
	}
}

func TestPreviewCancellation(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("MARK", dir+"/created")
	fake := `#!/bin/sh
if [ "$3" = preview ];then
 touch "$MARK"; sleep .3; echo 42; exit 1
fi
[ "$3" = close ] && [ "$6" = 42 ]
`
	if err := os.WriteFile(dir+"/node.exe", []byte(fake), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := session{ctx: ctx}
	done := make(chan error, 1)
	go func() { done <- s.acquirePreview() }()
	deadline := time.After(3 * time.Second)
	for {
		if _, err := os.Stat(dir + "/created"); err == nil {
			break
		}
		select {
		case <-deadline:
			t.Fatal("no tab")
		case <-time.After(10 * time.Millisecond):
		}
	}
	cancel()
	if err := <-done; err == nil {
		t.Fatal("expected helper error")
	}
	if err := s.windows(t.Context(), "close"); err != nil {
		t.Fatal(err)
	}
}

func TestDeviceChoice(t *testing.T) {
	devices := []candidate{{Name: "A", State: "shutdown"}, {Name: "B", State: "booted"}}
	if got, err := choose(devices, ""); got != "A" || err != nil {
		t.Fatalf("%q %v", got, err)
	}
	if _, err := choose(devices, "B"); err == nil {
		t.Fatal("took running device")
	}
	devices = append(devices, candidate{Name: "C", State: "shutdown"})
	if _, err := choose(devices, ""); err == nil {
		t.Fatal("ambiguous choice")
	}
	if got, err := choose(devices, "C"); got != "C" || err != nil {
		t.Fatalf("%q %v", got, err)
	}
}
func TestDevLink(t *testing.T) {
	s := session{scheme: "exp+sample", port: 8105}
	if got := s.link(); got != "exp+sample://expo-development-client/?url=http%3A%2F%2F127.0.0.1%3A8105" {
		t.Fatal(got)
	}
}

func TestWorkspaceFlags(t *testing.T) {
	if os.Getenv("EXPO_TEST_CLI") == "1" {
		os.Args = append([]string{"expo-session"}, os.Args[3:]...)
		main()
		os.Exit(0)
	}
	for _, args := range [][]string{{"start", "--workspace", "."}, {"start", "--workspace=", "--project", "apps/b"}, {"start", "--workspace", ".", "--project="}} {
		cmd := exec.Command(os.Args[0], append([]string{"-test.run=^TestWorkspaceFlags$", "--"}, args...)...)
		cmd.Dir = t.TempDir()
		cmd.Env = append(os.Environ(), "EXPO_TEST_CLI=1")
		var stderr strings.Builder
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err == nil || cmd.ProcessState.ExitCode() != 1 || len(out) != 0 || stderr.String() != "--workspace requires a nonempty workspace and --project directory\n" {
			t.Fatalf("%v: %q %q %v", args, out, stderr.String(), err)
		}
	}
}
