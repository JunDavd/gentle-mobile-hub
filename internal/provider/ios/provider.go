package ios

import (
	"context"
	"encoding/json"
	"fmt"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/JunDavd/gentle-mobile-hub/internal/domain"
)

const simRuntimePrefix = "com.apple.CoreSimulator.SimRuntime."

// Options configures the iOS Simulator DeviceProvider adapter.
type Options struct {
	BootTimeout time.Duration
	// GOOS overrides runtime.GOOS for cross-platform testing.
	GOOS string
}

// Provider manages Apple iOS Simulators via `xcrun simctl` on macOS.
type Provider struct {
	bootTimeout time.Duration
	runner      domain.CommandRunner
	goos        string
}

var _ domain.DeviceProvider = (*Provider)(nil)

// New constructs an iOS DeviceProvider using the given CommandRunner and options.
func New(runner domain.CommandRunner, opts Options) *Provider {
	goos := strings.TrimSpace(opts.GOOS)
	if goos == "" {
		goos = runtime.GOOS
	}
	if opts.BootTimeout <= 0 {
		opts.BootTimeout = 3 * time.Minute
	}
	return &Provider{
		bootTimeout: opts.BootTimeout,
		runner:      runner,
		goos:        goos,
	}
}

// Platform returns domain.PlatformIOS.
func (p *Provider) Platform() domain.Platform {
	return domain.PlatformIOS
}

// List enumerates available iOS Simulators via `xcrun simctl list devices available -j`.
func (p *Provider) List(ctx context.Context) ([]domain.Device, error) {
	if err := p.requireDarwin(); err != nil {
		return nil, err
	}

	res, err := p.runner.Run(ctx, "xcrun", "simctl", "list", "devices", "available", "-j")
	if err != nil {
		return nil, fmt.Errorf("xcrun simctl list devices: %w", err)
	}

	var payload simctlDeviceList
	if err := json.Unmarshal([]byte(res.Stdout), &payload); err != nil {
		return nil, fmt.Errorf("parse simctl device list JSON: %w", err)
	}

	devices := make([]domain.Device, 0)
	for runtimeID, sims := range payload.Devices {
		osVersion := ParseRuntimeOSVersion(runtimeID)
		for _, sim := range sims {
			if sim.IsAvailable != nil && !*sim.IsAvailable {
				continue
			}
			devices = append(devices, domain.Device{
				ID:        sim.UDID,
				Name:      sim.Name,
				Platform:  domain.PlatformIOS,
				State:     mapSimctlState(sim.State),
				OSVersion: osVersion,
			})
		}
	}

	sort.Slice(devices, func(i, j int) bool {
		if devices[i].OSVersion != devices[j].OSVersion {
			return devices[i].OSVersion < devices[j].OSVersion
		}
		if devices[i].Name != devices[j].Name {
			return devices[i].Name < devices[j].Name
		}
		return devices[i].ID < devices[j].ID
	})

	return devices, nil
}

// Boot starts an iOS Simulator matched by UDID or name. Wait for services even if the simulator was already booted.
func (p *Provider) Boot(ctx context.Context, idOrName string) (domain.Device, error) {
	if err := p.requireDarwin(); err != nil {
		return domain.Device{}, err
	}

	idOrName, err := validateArg("simulator UDID or name", idOrName)
	if err != nil {
		return domain.Device{}, err
	}

	ctx, cancel := context.WithTimeout(ctx, p.bootTimeout)
	defer cancel()
	devices, err := p.List(ctx)
	if err != nil {
		return domain.Device{}, err
	}

	target, ok := matchSimulator(devices, idOrName)
	if !ok {
		return domain.Device{}, fmt.Errorf("%w: iOS simulator %q not found", domain.ErrNotFound, idOrName)
	}
	if target.State != domain.StateBooted && target.State != domain.StateBooting {
		res, err := p.runner.Run(ctx, "xcrun", "simctl", "boot", target.ID)
		if err != nil && !strings.Contains(strings.ToLower(res.Stderr), "current state: booted") {
			return domain.Device{}, fmt.Errorf("xcrun simctl boot %q: %w (stderr: %s)", target.ID, err, strings.TrimSpace(res.Stderr))
		}
	}
	if _, err := p.runner.Run(ctx, "xcrun", "simctl", "bootstatus", target.ID); err != nil {
		return domain.Device{}, fmt.Errorf("wait for iOS simulator %q: %w", target.ID, err)
	}
	target.State = domain.StateBooted
	return target, nil
}

// Install installs an app bundle or archive onto a booted iOS Simulator via `xcrun simctl install`.
func (p *Provider) Install(ctx context.Context, deviceID string, artifactPath string) error {
	if err := p.requireDarwin(); err != nil {
		return err
	}

	deviceID, err := validateArg("device id", deviceID)
	if err != nil {
		return err
	}
	artifactPath, err = validateArg("artifact path", artifactPath)
	if err != nil {
		return err
	}

	res, err := p.runner.Run(ctx, "xcrun", "simctl", "install", deviceID, artifactPath)
	if err != nil {
		return fmt.Errorf("xcrun simctl install on %q: %w (stderr: %s)", deviceID, err, strings.TrimSpace(res.Stderr))
	}
	return nil
}

// Shutdown stops an iOS Simulator via `xcrun simctl shutdown`.
func (p *Provider) Shutdown(ctx context.Context, deviceID string) error {
	if err := p.requireDarwin(); err != nil {
		return err
	}

	deviceID, err := validateArg("device id", deviceID)
	if err != nil {
		return err
	}

	res, err := p.runner.Run(ctx, "xcrun", "simctl", "shutdown", deviceID)
	if err != nil {
		if !strings.Contains(strings.ToLower(res.Stderr), "current state: shutdown") {
			return fmt.Errorf("xcrun simctl shutdown %q: %w (stderr: %s)", deviceID, err, strings.TrimSpace(res.Stderr))
		}
	}
	return nil
}

// Doctor reports whether macOS Xcode simctl is available on the host.
func (p *Provider) Doctor(ctx context.Context) []domain.DoctorCheck {
	if p.goos != "darwin" {
		return []domain.DoctorCheck{
			{
				Name:     "ios-simctl",
				OK:       false,
				Detail:   fmt.Sprintf("iOS simulators require macOS with Xcode (current OS: %s)", p.goos),
				Required: false,
			},
		}
	}

	xcrunPath, err := p.runner.LookPath("xcrun")
	if err != nil {
		return []domain.DoctorCheck{
			{
				Name:     "ios-simctl",
				OK:       false,
				Detail:   "xcrun not found on PATH; install Xcode Command Line Tools",
				Required: true,
			},
		}
	}

	res, err := p.runner.Run(ctx, "xcrun", "--find", "simctl")
	if err != nil {
		return []domain.DoctorCheck{
			{
				Name:     "ios-simctl",
				OK:       false,
				Detail:   fmt.Sprintf("xcrun found at %s, but simctl is unavailable; install full Xcode", xcrunPath),
				Required: true,
			},
		}
	}

	detail := strings.TrimSpace(res.Stdout)
	if detail == "" {
		detail = xcrunPath
	}
	return []domain.DoctorCheck{
		{
			Name:     "ios-simctl",
			OK:       true,
			Detail:   detail,
			Required: true,
		},
	}
}

// ParseRuntimeOSVersion converts a CoreSimulator runtime identifier such as
// "com.apple.CoreSimulator.SimRuntime.iOS-18-2" into "iOS 18.2".
func ParseRuntimeOSVersion(runtimeID string) string {
	trimmed := strings.TrimSpace(strings.TrimPrefix(runtimeID, simRuntimePrefix))
	if trimmed == "" {
		return ""
	}
	osName, ver, ok := strings.Cut(trimmed, "-")
	if !ok || ver == "" {
		return trimmed
	}
	return osName + " " + strings.ReplaceAll(ver, "-", ".")
}

type simctlDeviceList struct {
	Devices map[string][]simctlDevice `json:"devices"`
}

type simctlDevice struct {
	UDID        string `json:"udid"`
	Name        string `json:"name"`
	State       string `json:"state"`
	IsAvailable *bool  `json:"isAvailable"`
}

func (p *Provider) requireDarwin() error {
	if p.goos != "darwin" {
		return fmt.Errorf("%w: iOS simulators require macOS with Xcode (current OS: %s)", domain.ErrUnsupportedPlatform, p.goos)
	}
	return nil
}

func matchSimulator(devices []domain.Device, idOrName string) (domain.Device, bool) {
	// Prefer exact UDID match.
	for _, d := range devices {
		if d.ID == idOrName {
			return d, true
		}
	}
	// Then match by name, preferring an already booted simulator if duplicates exist.
	var fallback *domain.Device
	for i := range devices {
		d := devices[i]
		if d.Name == idOrName {
			if d.State == domain.StateBooted {
				return d, true
			}
			if fallback == nil {
				copyDev := d
				fallback = &copyDev
			}
		}
	}
	if fallback != nil {
		return *fallback, true
	}
	return domain.Device{}, false
}

func mapSimctlState(raw string) domain.DeviceState {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "booted":
		return domain.StateBooted
	case "booting", "creating":
		return domain.StateBooting
	case "shutdown", "shutting down":
		return domain.StateShutdown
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
