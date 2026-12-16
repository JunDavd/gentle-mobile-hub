package android

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/JunDavd/gentle-mobile-hub/internal/domain"
)

const defaultPollInterval = 500 * time.Millisecond

// EmulatorStarter launches an Android emulator process detached from the boot request.
type EmulatorStarter func(ctx context.Context, env []string, bin string, args ...string) error

// Options configures the Android DeviceProvider adapter.
type Options struct {
	BootTimeout  time.Duration
	AndroidHome  string
	Env          func(string) string
	Stat         func(string) bool
	FileExists   func(string) bool
	Starter      EmulatorStarter
	PollInterval time.Duration
}

// Provider manages Android Virtual Devices (AVDs) via emulator and adb.
type Provider struct {
	bootTimeout  time.Duration
	runner       domain.CommandRunner
	androidHome  string
	env          func(string) string
	stat         func(string) bool
	fileExists   func(string) bool
	starter      EmulatorStarter
	pollInterval time.Duration
}

var _ domain.DeviceProvider = (*Provider)(nil)

// New constructs an Android DeviceProvider using the given CommandRunner and options.
func New(runner domain.CommandRunner, opts Options) *Provider {
	envFn := opts.Env
	if envFn == nil {
		envFn = os.Getenv
	}
	statFn := opts.Stat
	if statFn == nil {
		statFn = isDir
	}
	fileExistsFn := opts.FileExists
	if fileExistsFn == nil {
		fileExistsFn = isRegularFile
	}
	starter := opts.Starter
	if starter == nil {
		starter = defaultEmulatorStarter
	}
	pollInterval := opts.PollInterval
	if pollInterval <= 0 {
		pollInterval = defaultPollInterval
	}

	if opts.BootTimeout <= 0 {
		opts.BootTimeout = 3 * time.Minute
	}
	return &Provider{
		bootTimeout:  opts.BootTimeout,
		runner:       runner,
		androidHome:  strings.TrimSpace(opts.AndroidHome),
		env:          envFn,
		stat:         statFn,
		fileExists:   fileExistsFn,
		starter:      starter,
		pollInterval: pollInterval,
	}
}

// Platform returns domain.PlatformAndroid.
func (p *Provider) Platform() domain.Platform {
	return domain.PlatformAndroid
}

// DiscoverSDK locates the Android SDK directory by checking configuredHome,
// standard environment variables, and well-known OS installation directories.
func DiscoverSDK(configuredHome string, env func(string) string, stat func(string) bool) string {
	if env == nil {
		env = os.Getenv
	}
	if stat == nil {
		stat = isDir
	}

	candidates := make([]string, 0, 9)
	addCandidate := func(path string) {
		path = strings.TrimSpace(path)
		if path != "" {
			candidates = append(candidates, path)
		}
	}

	addCandidate(configuredHome)
	addCandidate(env("ANDROID_HOME"))
	addCandidate(env("ANDROID_SDK_ROOT"))

	if home := strings.TrimSpace(env("HOME")); home != "" {
		addCandidate(joinSDKPath(home, "Android", "Sdk"))
		addCandidate(joinSDKPath(home, "Library", "Android", "sdk"))
	}
	if userProfile := strings.TrimSpace(env("USERPROFILE")); userProfile != "" {
		addCandidate(joinSDKPath(userProfile, "Android", "Sdk"))
	}
	if localAppData := strings.TrimSpace(env("LOCALAPPDATA")); localAppData != "" {
		addCandidate(joinSDKPath(localAppData, "Android", "Sdk"))
	}

	addCandidate(`C:\Android`)
	addCandidate("/usr/local/share/android-sdk")

	for _, cand := range candidates {
		if stat(cand) {
			return cand
		}
	}
	return ""
}

// List combines configured AVDs from `emulator -list-avds` with running devices
// from `adb devices -l`.
func (p *Provider) List(ctx context.Context) ([]domain.Device, error) {
	adbBin, err := p.resolveTool("adb")
	if err != nil {
		return nil, err
	}
	emuBin, err := p.resolveTool("emulator")
	if err != nil {
		return nil, err
	}

	sdkEnv := p.sdkEnv()

	avdRes, err := p.runner.RunWithEnv(ctx, sdkEnv, emuBin, "-list-avds")
	if err != nil {
		return nil, fmt.Errorf("list android AVDs: %w", err)
	}
	avds := parseAVDList(avdRes.Stdout)

	adbDevices, err := p.listADBDevices(ctx, adbBin, sdkEnv)
	if err != nil {
		return nil, err
	}

	matchedAVDs := make(map[string]bool, len(adbDevices))
	devices := make([]domain.Device, 0, len(adbDevices)+len(avds))

	for _, dev := range adbDevices {
		name := dev.model
		if strings.HasPrefix(dev.serial, "emulator-") && dev.state == domain.StateBooted {
			if avdName := p.queryEmulatorAVDName(ctx, adbBin, sdkEnv, dev.serial); avdName != "" {
				name = avdName
				matchedAVDs[avdName] = true
			}
		}
		if name == "" {
			name = dev.serial
		}
		devices = append(devices, domain.Device{
			ID:       dev.serial,
			Name:     name,
			Platform: domain.PlatformAndroid,
			State:    dev.state,
		})
	}

	for _, avd := range avds {
		if matchedAVDs[avd] {
			continue
		}
		devices = append(devices, domain.Device{
			ID:       avd,
			Name:     avd,
			Platform: domain.PlatformAndroid,
			State:    domain.StateShutdown,
		})
	}

	sort.Slice(devices, func(i, j int) bool {
		if devices[i].Name != devices[j].Name {
			return devices[i].Name < devices[j].Name
		}
		return devices[i].ID < devices[j].ID
	})

	return devices, nil
}

// Boot ensures the requested Android emulator is running, starting it headlessly
// and polling `adb devices -l` until it reaches the booted state.
func (p *Provider) Boot(ctx context.Context, idOrName string) (domain.Device, error) {
	idOrName, err := validateArg("device id or AVD name", idOrName)
	if err != nil {
		return domain.Device{}, err
	}

	ctx, cancel := context.WithTimeout(ctx, p.bootTimeout)
	defer cancel()
	devices, err := p.List(ctx)
	if err != nil {
		return domain.Device{}, err
	}

	existingSerials := make(map[string]bool, len(devices))
	var target *domain.Device
	for i := range devices {
		d := devices[i]
		if d.State == domain.StateBooted {
			existingSerials[d.ID] = true
		}
		if d.ID == idOrName || d.Name == idOrName {
			if d.State == domain.StateBooted {
				return p.waitForAndroid(ctx, d)
			}
			copyDev := d
			target = &copyDev
		}
	}
	if target == nil {
		return domain.Device{}, fmt.Errorf("%w: android AVD %q not found", domain.ErrNotFound, idOrName)
	}

	emuBin, err := p.resolveTool("emulator")
	if err != nil {
		return domain.Device{}, err
	}
	adbBin, err := p.resolveTool("adb")
	if err != nil {
		return domain.Device{}, err
	}

	sdkEnv := p.sdkEnv()
	avdName := target.Name
	if err := p.starter(ctx, sdkEnv, emuBin, "-avd", avdName, "-no-window", "-no-audio", "-no-boot-anim"); err != nil {
		return domain.Device{}, fmt.Errorf("start android emulator %q: %w", avdName, err)
	}

	ticker := time.NewTicker(p.pollInterval)
	defer ticker.Stop()

	for {
		if booted, ok, err := p.findBootedAVD(ctx, adbBin, sdkEnv, avdName, existingSerials); err != nil {
			if ctx.Err() != nil {
				return domain.Device{}, ctx.Err()
			}
		} else if ok {
			return p.waitForAndroid(ctx, booted)
		}

		select {
		case <-ctx.Done():
			return domain.Device{}, fmt.Errorf("wait for android emulator %q to boot: %w", avdName, ctx.Err())
		case <-ticker.C:
		}
	}
}

// ADB accepts commands before Android services finish booting.
func (p *Provider) waitForAndroid(ctx context.Context, device domain.Device) (domain.Device, error) {
	adb, err := p.resolveTool("adb")
	if err != nil {
		return domain.Device{}, err
	}
	env := p.sdkEnv()
	ticker := time.NewTicker(p.pollInterval)
	defer ticker.Stop()
	for {
		res, err := p.runner.RunWithEnv(ctx, env, adb, "-s", device.ID, "shell", "getprop", "sys.boot_completed")
		if err == nil && strings.TrimSpace(res.Stdout) == "1" {
			return device, nil
		}
		select {
		case <-ctx.Done():
			return domain.Device{}, fmt.Errorf("wait for Android services on %q: %w", device.ID, ctx.Err())
		case <-ticker.C:
		}
	}
}

// Install installs an APK onto the target Android device using `adb -s <id> install -r <path>`.
func (p *Provider) Install(ctx context.Context, deviceID string, artifactPath string) error {
	deviceID, err := validateArg("device id", deviceID)
	if err != nil {
		return err
	}
	artifactPath, err = validateArg("artifact path", artifactPath)
	if err != nil {
		return err
	}

	adbBin, err := p.resolveTool("adb")
	if err != nil {
		return err
	}

	res, err := p.runner.RunWithEnv(ctx, p.sdkEnv(), adbBin, "-s", deviceID, "install", "-r", artifactPath)
	if err != nil {
		return fmt.Errorf("adb install on %q: %w (stderr: %s)", deviceID, err, strings.TrimSpace(res.Stderr))
	}
	if strings.Contains(res.Stdout, "Failure [") || strings.Contains(res.Stderr, "Failure [") {
		msg := strings.TrimSpace(res.Stdout)
		if msg == "" {
			msg = strings.TrimSpace(res.Stderr)
		}
		return fmt.Errorf("adb install on %q failed: %s", deviceID, msg)
	}
	return nil
}

// Shutdown stops a running Android emulator via `adb -s <id> emu kill`.
func (p *Provider) Shutdown(ctx context.Context, deviceID string) error {
	deviceID, err := validateArg("device id", deviceID)
	if err != nil {
		return err
	}

	adbBin, err := p.resolveTool("adb")
	if err != nil {
		return err
	}

	res, err := p.runner.RunWithEnv(ctx, p.sdkEnv(), adbBin, "-s", deviceID, "emu", "kill")
	if err != nil {
		return fmt.Errorf("adb emu kill on %q: %w (stderr: %s)", deviceID, err, strings.TrimSpace(res.Stderr))
	}
	return nil
}

// Doctor checks availability of adb, emulator, and ffmpeg.
func (p *Provider) Doctor(_ context.Context) []domain.DoctorCheck {
	checks := make([]domain.DoctorCheck, 0, 3)

	if path, err := p.resolveTool("adb"); err == nil {
		checks = append(checks, domain.DoctorCheck{
			Name:     "adb",
			OK:       true,
			Detail:   path,
			Required: true,
		})
	} else {
		checks = append(checks, domain.DoctorCheck{
			Name:     "adb",
			OK:       false,
			Detail:   "adb not found in Android SDK or PATH; install Android SDK platform-tools",
			Required: true,
		})
	}

	if path, err := p.resolveTool("emulator"); err == nil {
		checks = append(checks, domain.DoctorCheck{
			Name:     "emulator",
			OK:       true,
			Detail:   path,
			Required: true,
		})
	} else {
		checks = append(checks, domain.DoctorCheck{
			Name:     "emulator",
			OK:       false,
			Detail:   "emulator not found in Android SDK or PATH; install Android SDK emulator",
			Required: true,
		})
	}

	if path, err := p.runner.LookPath("ffmpeg"); err == nil {
		checks = append(checks, domain.DoctorCheck{
			Name:     "ffmpeg",
			OK:       true,
			Detail:   path,
			Required: false,
		})
	} else {
		checks = append(checks, domain.DoctorCheck{
			Name:     "ffmpeg",
			OK:       false,
			Detail:   "ffmpeg not found on PATH (optional, improves media transcoding)",
			Required: false,
		})
	}

	return checks
}

type adbDeviceEntry struct {
	serial string
	state  domain.DeviceState
	model  string
}

func (p *Provider) listADBDevices(ctx context.Context, adbBin string, sdkEnv []string) ([]adbDeviceEntry, error) {
	res, err := p.runner.RunWithEnv(ctx, sdkEnv, adbBin, "devices", "-l")
	if err != nil {
		return nil, fmt.Errorf("adb devices -l: %w", err)
	}
	return parseADBDevices(res.Stdout), nil
}

func (p *Provider) queryEmulatorAVDName(ctx context.Context, adbBin string, sdkEnv []string, serial string) string {
	res, err := p.runner.RunWithEnv(ctx, sdkEnv, adbBin, "-s", serial, "emu", "avd", "name")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(res.Stdout, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || trimmed == "OK" {
			continue
		}
		return trimmed
	}
	return ""
}

func (p *Provider) findBootedAVD(
	ctx context.Context,
	adbBin string,
	sdkEnv []string,
	avdName string,
	existingSerials map[string]bool,
) (domain.Device, bool, error) {
	entries, err := p.listADBDevices(ctx, adbBin, sdkEnv)
	if err != nil {
		return domain.Device{}, false, err
	}

	for _, entry := range entries {
		if entry.state != domain.StateBooted || !strings.HasPrefix(entry.serial, "emulator-") {
			continue
		}
		name := p.queryEmulatorAVDName(ctx, adbBin, sdkEnv, entry.serial)
		if name == avdName {
			return domain.Device{
				ID:       entry.serial,
				Name:     avdName,
				Platform: domain.PlatformAndroid,
				State:    domain.StateBooted,
			}, true, nil
		}
		if name == "" && !existingSerials[entry.serial] {
			return domain.Device{
				ID:       entry.serial,
				Name:     avdName,
				Platform: domain.PlatformAndroid,
				State:    domain.StateBooted,
			}, true, nil
		}
	}
	return domain.Device{}, false, nil
}

func (p *Provider) sdkRoot() string {
	return DiscoverSDK(p.androidHome, p.env, p.stat)
}

func (p *Provider) sdkEnv() []string {
	root := p.sdkRoot()
	if root == "" {
		return nil
	}
	return []string{
		"ANDROID_HOME=" + root,
		"ANDROID_SDK_ROOT=" + root,
	}
}

func (p *Provider) resolveTool(tool string) (string, error) {
	if root := p.sdkRoot(); root != "" {
		var rels []string
		switch tool {
		case "adb":
			rels = []string{
				joinSDKPath(root, "platform-tools", "adb"),
				joinSDKPath(root, "platform-tools", "adb.exe"),
			}
		case "emulator":
			rels = []string{
				joinSDKPath(root, "emulator", "emulator"),
				joinSDKPath(root, "emulator", "emulator.exe"),
			}
		}
		for _, candidate := range rels {
			if p.fileExists(candidate) {
				return candidate, nil
			}
		}
	}
	return p.runner.LookPath(tool)
}

func parseAVDList(out string) []string {
	var avds []string
	seen := make(map[string]bool)
	for _, line := range strings.Split(out, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.Contains(trimmed, "|") && (strings.HasPrefix(trimmed, "INFO") || strings.HasPrefix(trimmed, "WARNING")) {
			continue
		}
		if !seen[trimmed] {
			seen[trimmed] = true
			avds = append(avds, trimmed)
		}
	}
	return avds
}

func parseADBDevices(out string) []adbDeviceEntry {
	var entries []adbDeviceEntry
	for _, line := range strings.Split(out, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "List of devices") || strings.HasPrefix(trimmed, "*") {
			continue
		}
		fields := strings.Fields(trimmed)
		if len(fields) < 2 {
			continue
		}
		serial := fields[0]
		state := mapADBState(fields[1])
		model := ""
		for _, field := range fields[2:] {
			if strings.HasPrefix(field, "model:") {
				model = strings.TrimPrefix(field, "model:")
				break
			}
		}
		entries = append(entries, adbDeviceEntry{
			serial: serial,
			state:  state,
			model:  model,
		})
	}
	return entries
}

func mapADBState(raw string) domain.DeviceState {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "device":
		return domain.StateBooted
	case "offline", "bootloader":
		return domain.StateBooting
	default:
		return domain.StateUnknown
	}
}

func validateArg(field, value string) (string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "", fmt.Errorf("%w: %s is required", domain.ErrInvalidInput, field)
	}
	if strings.HasPrefix(trimmed, "-") {
		return "", fmt.Errorf("%w: %s must not start with '-': %q", domain.ErrInvalidInput, field, trimmed)
	}
	return trimmed, nil
}

func joinSDKPath(base string, elems ...string) string {
	if strings.Contains(base, `\`) {
		parts := append([]string{strings.TrimRight(base, `\`)}, elems...)
		return strings.Join(parts, `\`)
	}
	parts := append([]string{base}, elems...)
	return filepath.Join(parts...)
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func isRegularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func defaultEmulatorStarter(_ context.Context, env []string, bin string, args ...string) error {
	cmd := exec.Command(bin, args...)
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() {
		_ = cmd.Wait()
	}()
	return nil
}
