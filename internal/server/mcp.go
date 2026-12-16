package server

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"strings"
	"time"

	"github.com/JunDavd/gentle-mobile-hub/internal/domain"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var (
	unixAbsPathRe = regexp.MustCompile(`(^|[\s:'"(])(/[A-Za-z0-9._-]+(?:/[^\s:'")]+)+)`)
	winAbsPathRe  = regexp.MustCompile(`(^|[\s:'"(])([A-Za-z]:\\[^\s:'")]+)`)
)

type deviceListInput struct {
	Platform string `json:"platform,omitempty" jsonschema:"Optional platform filter: android or ios. Leave empty to list all platforms."`
}

type deviceListOutput struct {
	Devices []domain.Device `json:"devices"`
}

type deviceBootInput struct {
	Platform string `json:"platform" jsonschema:"Target platform: android or ios."`
	Device   string `json:"device" jsonschema:"Device ID or name to boot."`
}

type deviceInstallInput struct {
	Platform     string `json:"platform" jsonschema:"Target platform: android or ios."`
	DeviceID     string `json:"deviceId" jsonschema:"Target booted device ID."`
	ArtifactID   string `json:"artifactId,omitempty" jsonschema:"Artifact ID returned by POST /v1/artifacts (preferred for remote clients)."`
	ArtifactPath string `json:"artifactPath,omitempty" jsonschema:"Host filesystem path to an app binary (used only when artifactId is empty)."`
}

type deviceInstallOutput struct {
	Installed  bool            `json:"installed"`
	Platform   domain.Platform `json:"platform"`
	DeviceID   string          `json:"deviceId"`
	ArtifactID string          `json:"artifactId,omitempty"`
}

type deviceActInput struct {
	Platform       string `json:"platform" jsonschema:"Target platform: android or ios."`
	DeviceID       string `json:"deviceId" jsonschema:"Target booted device ID."`
	Action         string `json:"action" jsonschema:"Semantic UI action: snapshot, press, fill, open, screenshot, or logs."`
	Target         string `json:"target,omitempty" jsonschema:"Target element reference, label, or deep-link URL."`
	Text           string `json:"text,omitempty" jsonschema:"Text value for fill actions."`
	PackageID      string `json:"packageId,omitempty" jsonschema:"Application package or bundle identifier."`
	TimeoutSeconds int    `json:"timeoutSeconds,omitempty" jsonschema:"Optional action timeout in seconds."`
}

type deviceShutdownInput struct {
	Platform string `json:"platform" jsonschema:"Target platform: android or ios."`
	DeviceID string `json:"deviceId" jsonschema:"Device ID to shut down."`
}

type deviceShutdownOutput struct {
	Shutdown bool            `json:"shutdown"`
	Platform domain.Platform `json:"platform"`
	DeviceID string          `json:"deviceId"`
}

// NewMCPServer constructs the MCP server and registers the 5 core device control tools.
func NewMCPServer(version string, devices domain.DeviceManager, ui domain.UIDriver, artifacts domain.ArtifactStore) *mcp.Server {
	if strings.TrimSpace(version) == "" {
		version = "dev"
	}

	s := mcp.NewServer(&mcp.Implementation{
		Name:    "gentle-mobile-hub",
		Version: version,
	}, nil)

	mcp.AddTool(s, &mcp.Tool{
		Name:        "device_list",
		Description: "List available Android emulators and iOS simulators.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in deviceListInput) (*mcp.CallToolResult, deviceListOutput, error) {
		if devices == nil {
			return nil, deviceListOutput{}, errors.New("device manager unavailable")
		}

		var platform domain.Platform
		if strings.TrimSpace(in.Platform) != "" {
			parsed, err := domain.ParsePlatform(in.Platform)
			if err != nil {
				return nil, deviceListOutput{}, formatToolError(err)
			}
			platform = parsed
		}

		list, err := devices.List(ctx, platform)
		if err != nil {
			return nil, deviceListOutput{}, formatToolError(err)
		}
		if list == nil {
			list = []domain.Device{}
		}
		return nil, deviceListOutput{Devices: list}, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "device_boot",
		Description: "Boot an Android emulator or iOS simulator and return its live streaming preview URL.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in deviceBootInput) (*mcp.CallToolResult, domain.BootResult, error) {
		if devices == nil {
			return nil, domain.BootResult{}, errors.New("device manager unavailable")
		}

		platform, err := domain.ParsePlatform(in.Platform)
		if err != nil {
			return nil, domain.BootResult{}, formatToolError(err)
		}
		target := strings.TrimSpace(in.Device)
		if target == "" {
			return nil, domain.BootResult{}, formatToolError(fmt.Errorf("%w: device is required", domain.ErrInvalidInput))
		}

		res, err := devices.Boot(ctx, platform, target)
		if err != nil {
			return nil, domain.BootResult{}, formatToolError(err)
		}
		return nil, res, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "device_install",
		Description: "Install an uploaded artifact (by artifactId) or host binary (by artifactPath) onto a booted device.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in deviceInstallInput) (*mcp.CallToolResult, deviceInstallOutput, error) {
		if devices == nil {
			return nil, deviceInstallOutput{}, errors.New("device manager unavailable")
		}

		platform, err := domain.ParsePlatform(in.Platform)
		if err != nil {
			return nil, deviceInstallOutput{}, formatToolError(err)
		}
		deviceID := strings.TrimSpace(in.DeviceID)
		if deviceID == "" {
			return nil, deviceInstallOutput{}, formatToolError(fmt.Errorf("%w: deviceId is required", domain.ErrInvalidInput))
		}

		artifactID := strings.TrimSpace(in.ArtifactID)
		artifactPath := strings.TrimSpace(in.ArtifactPath)

		var installPath string
		switch {
		case artifactID != "":
			if artifacts == nil {
				return nil, deviceInstallOutput{}, errors.New("artifact store unavailable")
			}
			art, err := artifacts.Get(artifactID)
			if err != nil {
				return nil, deviceInstallOutput{}, formatToolError(err)
			}
			installPath = art.Path
		case artifactPath != "":
			installPath = artifactPath
		default:
			return nil, deviceInstallOutput{}, formatToolError(fmt.Errorf("%w: either artifactId or artifactPath is required", domain.ErrInvalidInput))
		}

		if err := devices.Install(ctx, platform, deviceID, installPath); err != nil {
			return nil, deviceInstallOutput{}, formatToolError(err)
		}
		devices.Touch(deviceID)

		return nil, deviceInstallOutput{
			Installed:  true,
			Platform:   platform,
			DeviceID:   deviceID,
			ArtifactID: artifactID,
		}, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "device_act",
		Description: "Perform a semantic UI action (snapshot, press, fill, open, screenshot, logs) on a booted device.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in deviceActInput) (*mcp.CallToolResult, any, error) {
		if ui == nil {
			return nil, nil, errors.New("UI driver unavailable")
		}
		if devices == nil {
			return nil, nil, errors.New("device manager unavailable")
		}

		platform, err := domain.ParsePlatform(in.Platform)
		if err != nil {
			return nil, nil, formatToolError(err)
		}
		deviceID := strings.TrimSpace(in.DeviceID)
		if deviceID == "" {
			return nil, nil, formatToolError(fmt.Errorf("%w: deviceId is required", domain.ErrInvalidInput))
		}
		action := domain.ActionKind(strings.ToLower(strings.TrimSpace(in.Action)))
		if !action.Valid() {
			return nil, nil, formatToolError(fmt.Errorf("%w: unsupported action %q (allowed: snapshot, press, fill, open, screenshot, logs)", domain.ErrInvalidInput, in.Action))
		}
		if in.TimeoutSeconds < 0 {
			return nil, nil, formatToolError(fmt.Errorf("%w: timeoutSeconds must be non-negative", domain.ErrInvalidInput))
		}

		req := domain.ActionRequest{
			DeviceID:  deviceID,
			Platform:  platform,
			Action:    action,
			Target:    in.Target,
			Text:      in.Text,
			PackageID: in.PackageID,
			Timeout:   time.Duration(in.TimeoutSeconds) * time.Second,
		}

		res, err := ui.Execute(ctx, req)
		if err != nil {
			return nil, nil, formatToolError(err)
		}
		devices.Touch(deviceID)

		content := make([]mcp.Content, 0, 2)
		text := res.Output
		if text == "" {
			if len(res.ImagePNG) > 0 {
				text = fmt.Sprintf("captured %s screenshot (%d bytes)", platform, len(res.ImagePNG))
			} else {
				text = "ok"
			}
		}
		content = append(content, &mcp.TextContent{Text: text})

		if len(res.ImagePNG) > 0 {
			mimeType := res.MIMEType
			if mimeType == "" {
				mimeType = "image/png"
			}
			content = append(content, &mcp.ImageContent{
				Data:     res.ImagePNG,
				MIMEType: mimeType,
			})
		}

		return &mcp.CallToolResult{Content: content}, nil, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "device_shutdown",
		Description: "Shut down a running Android emulator or iOS simulator.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in deviceShutdownInput) (*mcp.CallToolResult, deviceShutdownOutput, error) {
		if devices == nil {
			return nil, deviceShutdownOutput{}, errors.New("device manager unavailable")
		}

		platform, err := domain.ParsePlatform(in.Platform)
		if err != nil {
			return nil, deviceShutdownOutput{}, formatToolError(err)
		}
		deviceID := strings.TrimSpace(in.DeviceID)
		if deviceID == "" {
			return nil, deviceShutdownOutput{}, formatToolError(fmt.Errorf("%w: deviceId is required", domain.ErrInvalidInput))
		}

		if err := devices.Shutdown(ctx, platform, deviceID); err != nil {
			return nil, deviceShutdownOutput{}, formatToolError(err)
		}

		return nil, deviceShutdownOutput{
			Shutdown: true,
			Platform: platform,
			DeviceID: deviceID,
		}, nil
	})

	return s
}

// formatToolError translates domain and internal errors into clean messages
// without exposing host filesystem paths.
func formatToolError(err error) error {
	if err == nil {
		return nil
	}

	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		switch {
		case errors.Is(err, domain.ErrNotFound):
			return errors.New("not found")
		case errors.Is(err, domain.ErrInvalidInput):
			return errors.New("invalid input")
		default:
			return errors.New("host storage operation failed")
		}
	}

	switch {
	case errors.Is(err, domain.ErrUnauthorized):
		return errors.New("unauthorized")
	case errors.Is(err, domain.ErrArtifactTooLarge):
		return errors.New("artifact exceeds maximum allowed size")
	case errors.Is(err, domain.ErrSimulatorBundle):
		return domain.ErrSimulatorBundle
	case errors.Is(err, domain.ErrUnsupportedArtifact):
		return errors.New("unsupported artifact file extension (allowed: .apk, .ipa, .zip)")
	case errors.Is(err, domain.ErrToolUnavailable):
		return errors.New(sanitizeErrorText(err.Error()))
	case errors.Is(err, domain.ErrUnsupportedPlatform),
		errors.Is(err, domain.ErrInvalidInput),
		errors.Is(err, domain.ErrNotFound):
		return errors.New(sanitizeErrorText(err.Error()))
	default:
		return errors.New(sanitizeErrorText(err.Error()))
	}
}

func sanitizeErrorText(msg string) string {
	clean := unixAbsPathRe.ReplaceAllString(msg, "${1}<redacted-path>")
	clean = winAbsPathRe.ReplaceAllString(clean, "${1}<redacted-path>")
	return clean
}
