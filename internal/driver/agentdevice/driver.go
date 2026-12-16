package agentdevice

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/JunDavd/gentle-mobile-hub/internal/domain"
	"github.com/JunDavd/gentle-mobile-hub/internal/npmcli"
)

const defaultBinary = "agent-device"

// Options configures the agent-device UIDriver adapter.
type Options struct {
	Binary  string
	TempDir string
}

// Driver executes semantic UI automation commands via the `agent-device` CLI
// without shell interpolation.
type Driver struct {
	runner   domain.CommandRunner
	binary   string
	resolver npmcli.Resolver
	tempDir  string
}

var _ domain.UIDriver = (*Driver)(nil)

// New creates a new agent-device UIDriver.
func New(runner domain.CommandRunner, opts Options) *Driver {
	bin := strings.TrimSpace(opts.Binary)
	if bin == "" {
		bin = defaultBinary
	}
	return &Driver{
		runner:   runner,
		binary:   bin,
		resolver: npmcli.Host(),
		tempDir:  opts.TempDir,
	}
}

// Execute validates req and invokes `agent-device` with explicit argv slices.
func (d *Driver) Execute(ctx context.Context, req domain.ActionRequest) (domain.ActionResult, error) {
	if !req.Platform.Valid() {
		return domain.ActionResult{}, fmt.Errorf("%w: %q", domain.ErrUnsupportedPlatform, req.Platform)
	}
	if !req.Action.Valid() {
		return domain.ActionResult{}, fmt.Errorf("%w: unsupported action %q", domain.ErrInvalidInput, req.Action)
	}

	deviceID, err := validateSafeArg("deviceId", req.DeviceID)
	if err != nil {
		return domain.ActionResult{}, err
	}

	cmd, err := d.resolver.Resolve(d.binary, defaultBinary, d.runner.LookPath)
	if err != nil {
		return domain.ActionResult{}, err
	}

	runCtx := ctx
	var cancel context.CancelFunc
	if req.Timeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, req.Timeout)
		defer cancel()
	}

	switch req.Action {
	case domain.ActionSnapshot:
		args := []string{"snapshot", "--platform", string(req.Platform), "--device", deviceID}
		return d.runTextAction(runCtx, cmd, args)

	case domain.ActionPress:
		target, err := validateSafeArg("target", req.Target)
		if err != nil {
			return domain.ActionResult{}, err
		}
		args := []string{"press", "--platform", string(req.Platform), "--device", deviceID, target}
		return d.runTextAction(runCtx, cmd, args)

	case domain.ActionFill:
		target, err := validateSafeArg("target", req.Target)
		if err != nil {
			return domain.ActionResult{}, err
		}
		if req.Text == "" {
			return domain.ActionResult{}, fmt.Errorf("%w: text is required for fill action", domain.ErrInvalidInput)
		}
		args := []string{"fill", "--platform", string(req.Platform), "--device", deviceID, target, req.Text}
		return d.runTextAction(runCtx, cmd, args)

	case domain.ActionOpen:
		pkgID, err := validateSafeArg("packageId", req.PackageID)
		if err != nil {
			return domain.ActionResult{}, err
		}
		args := []string{"open", "--platform", string(req.Platform), "--device", deviceID, pkgID}
		return d.runTextAction(runCtx, cmd, args)

	case domain.ActionLogs:
		args := []string{"logs", "--platform", string(req.Platform), "--device", deviceID}
		return d.runTextAction(runCtx, cmd, args)

	case domain.ActionScreenshot:
		return d.runScreenshot(runCtx, cmd, req.Platform, deviceID)

	default:
		return domain.ActionResult{}, fmt.Errorf("%w: unsupported action %q", domain.ErrInvalidInput, req.Action)
	}
}

// Doctor checks whether `agent-device` is available on PATH.
func (d *Driver) Doctor(_ context.Context) domain.DoctorCheck {
	cmd, err := d.resolver.Resolve(d.binary, defaultBinary, d.runner.LookPath)
	if err != nil {
		detail := "agent-device not found on PATH; install with: npm install -g agent-device"
		if d.resolver.Windows {
			detail = fmt.Sprintf("%v; install with: npm install -g agent-device", err)
		}
		return domain.DoctorCheck{
			Name:     "agent-device",
			OK:       false,
			Detail:   detail,
			Required: true,
		}
	}
	return domain.DoctorCheck{
		Name:     "agent-device",
		OK:       true,
		Detail:   cmd.Path,
		Required: true,
	}
}

func (d *Driver) runTextAction(ctx context.Context, cmd npmcli.Command, args []string) (domain.ActionResult, error) {
	res, err := d.runner.Run(ctx, cmd.Path, cmd.Args(args)...)
	if err != nil {
		return domain.ActionResult{}, fmt.Errorf("agent-device %s: %w (stderr: %s)", args[0], err, strings.TrimSpace(res.Stderr))
	}
	return domain.ActionResult{
		Output: strings.TrimRight(res.Stdout, "\r\n"),
	}, nil
}

func (d *Driver) runScreenshot(ctx context.Context, cmd npmcli.Command, platform domain.Platform, deviceID string) (domain.ActionResult, error) {
	tmpFile, err := os.CreateTemp(d.tempDir, "gentle-mobile-screenshot-*.png")
	if err != nil {
		return domain.ActionResult{}, fmt.Errorf("create temp screenshot file: %w", err)
	}
	tmpPath := tmpFile.Name()
	_ = tmpFile.Close()
	defer os.Remove(tmpPath)

	args := []string{"screenshot", "--platform", string(platform), "--device", deviceID, tmpPath}
	res, err := d.runner.Run(ctx, cmd.Path, cmd.Args(args)...)
	if err != nil {
		return domain.ActionResult{}, fmt.Errorf("agent-device screenshot: %w (stderr: %s)", err, strings.TrimSpace(res.Stderr))
	}

	imgBytes, err := os.ReadFile(tmpPath)
	if err != nil {
		return domain.ActionResult{}, fmt.Errorf("read captured screenshot: %w", err)
	}
	if len(imgBytes) == 0 {
		return domain.ActionResult{}, fmt.Errorf("agent-device screenshot produced empty file")
	}

	return domain.ActionResult{
		Output:   strings.TrimRight(res.Stdout, "\r\n"),
		ImagePNG: imgBytes,
		MIMEType: "image/png",
	}, nil
}

func validateSafeArg(field, value string) (string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "", fmt.Errorf("%w: %s is required", domain.ErrInvalidInput, field)
	}
	if strings.HasPrefix(trimmed, "-") {
		return "", fmt.Errorf("%w: %s must not start with '-': %q", domain.ErrInvalidInput, field, trimmed)
	}
	return trimmed, nil
}
