// Package wslhost locates a Windows Android SDK and a shared Expo port from WSL.
package wslhost

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path"
	"strconv"
	"strings"
	"time"
)

type Host struct {
	ADB, SDK string
	Port     int
}

type snapshot struct {
	Roots []string
	Free  []int
}

// Discover checks, but does not reserve, the requested port (zero selects 8081..8100).
func Discover(ctx context.Context, requested int) (Host, error) {
	return discover(requested, func(first, last int) (snapshot, error) {
		ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "node.exe", "-e", windowsProbe, strconv.Itoa(first), strconv.Itoa(last))
		cmd.Dir = "/mnt/c"
		cmd.WaitDelay = time.Second
		data, err := cmd.Output()
		if ctx.Err() != nil {
			return snapshot{}, ctx.Err()
		}
		if err != nil {
			return snapshot{}, fmt.Errorf("Windows node.exe discovery: %w", err)
		}
		var s snapshot
		err = json.Unmarshal(data, &s)
		return s, err
	}, func(p string) bool {
		info, err := os.Stat(p)
		return err == nil && info.Mode().IsRegular()
	}, func(port int) bool {
		l, err := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(port))
		if err != nil {
			return false
		}
		return l.Close() == nil
	})
}

func discover(requested int, probe func(int, int) (snapshot, error), exists func(string) bool, free func(int) bool) (Host, error) {
	first, last := 8081, 8100
	if requested != 0 {
		if requested < 1024 || requested > 65535 {
			return Host{}, fmt.Errorf("port %d outside 1024..65535", requested)
		}
		first, last = requested, requested
	}
	s, err := probe(first, last)
	if err != nil {
		return Host{}, err
	}
	roots := []string{os.Getenv("ANDROID_HOME"), os.Getenv("ANDROID_SDK_ROOT")}
	roots = append(roots, s.Roots...)
	for _, root := range append(roots, `C:\Android`) {
		p := strings.ReplaceAll(root, `\`, "/")
		if strings.HasPrefix(p, "/mnt/") && len(p) >= 7 && p[6] == '/' {
			p = p[5:6] + ":" + p[6:]
		}
		if len(p) < 3 || p[1:3] != ":/" || !strings.ContainsAny(p[:1], "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ") {
			continue
		}
		drive, dir := strings.ToLower(p[:1]), path.Clean(p[2:])
		adb := path.Join("/mnt", drive, dir, "platform-tools/adb.exe")
		if !exists(adb) {
			continue
		}
		sdk := strings.ToUpper(drive) + ":" + strings.ReplaceAll(dir, "/", `\`)
		for _, port := range s.Free {
			if port >= first && port <= last && free(port) {
				return Host{adb, sdk, port}, nil
			}
		}
		if requested != 0 {
			return Host{}, fmt.Errorf("port %d unavailable on Windows or WSL", requested)
		}
		return Host{}, fmt.Errorf("no shared port available in 8081..8100")
	}
	return Host{}, fmt.Errorf("Windows Android SDK not found: set ANDROID_HOME to an SDK containing platform-tools/adb.exe")
}

// One native process checks the entire range; no paths are interpolated into code.
const windowsProbe = `
const net = require('net'), path = require('path'), env = process.env;
const roots = [env.ANDROID_HOME, env.ANDROID_SDK_ROOT];
const where = require('child_process').spawnSync(path.join(env.SystemRoot,'System32','where.exe'),
  ['adb.exe'], {encoding:'utf8', timeout:2000});
for (const adb of (where.stdout || '').split(/\r?\n/)) {
  if (path.basename(path.dirname(adb)).toLowerCase() === 'platform-tools')
    roots.push(path.dirname(path.dirname(adb)));
}
if (env.LOCALAPPDATA) roots.push(path.join(env.LOCALAPPDATA,'Android','Sdk'));
const ports = [];
for (let p = Number(process.argv[1]); p <= Number(process.argv[2]); p++) {
  ports.push(new Promise(resolve => {
    const server = net.createServer();
    server.once('error', () => resolve(null));
    server.listen(p, '127.0.0.1', () => server.close(() => resolve(p)));
  }));
}
Promise.all(ports).then(free => console.log(JSON.stringify({Roots:roots.filter(Boolean), Free:free.filter(Boolean)})));
`
