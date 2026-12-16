package npmcli

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// gpuiShim considers only stable releases under the local GPUI installation.
func gpuiShim(tool string) string {
	if tool != "agent-device" && tool != "expo-device-hub" {
		return ""
	}
	root := filepath.Clean(os.Getenv("APPDATA"))
	if !filepath.IsAbs(root) || strings.HasPrefix(root, `\\`) {
		return ""
	}
	devices := filepath.Join(root, "gentle-shell-gpui", "toolchain", "devices")
	dirs, err := os.ReadDir(devices)
	if err != nil {
		return ""
	}
	var best []uint64
	var shim string
	for _, dir := range dirs {
		suffix, ok := strings.CutPrefix(dir.Name(), tool+"-")
		if !ok || !dir.IsDir() {
			continue
		}
		version := releaseVersion(suffix)
		if slices.Compare(version, best) <= 0 {
			continue
		}
		path := filepath.Join(devices, dir.Name(), "node_modules", ".bin", tool+".cmd")
		if regular(path) {
			best, shim = version, path
		}
	}
	return shim
}

func releaseVersion(s string) []uint64 {
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return nil
	}
	version := make([]uint64, 3)
	for i, part := range parts {
		n, err := strconv.ParseUint(part, 10, 64)
		if err != nil || len(part) > 1 && part[0] == '0' {
			return nil
		}
		version[i] = n
	}
	return version
}
