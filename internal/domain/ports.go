package domain

import (
	"context"
	"io"
)

// CommandResult captures stdout, stderr, and exit code from an executed process.
type CommandResult struct {
	Stdout   string
	Stderr   string
	ExitCode int
}

// CommandRunner executes external commands safely without shell interpolation.
type CommandRunner interface {
	Run(ctx context.Context, name string, args ...string) (CommandResult, error)
	RunWithEnv(ctx context.Context, env []string, name string, args ...string) (CommandResult, error)
	LookPath(name string) (string, error)
}

// DeviceProvider manages simulator or emulator lifecycle for a single platform.
type DeviceProvider interface {
	Platform() Platform
	List(ctx context.Context) ([]Device, error)
	Boot(ctx context.Context, idOrName string) (Device, error)
	Install(ctx context.Context, deviceID string, artifactPath string) error
	Shutdown(ctx context.Context, deviceID string) error
	Doctor(ctx context.Context) []DoctorCheck
}

// DeviceManager orchestrates devices across platforms, streaming, and idle TTL cleanup.
type DeviceManager interface {
	List(ctx context.Context, platform Platform) ([]Device, error)
	Boot(ctx context.Context, platform Platform, idOrName string) (BootResult, error)
	Install(ctx context.Context, platform Platform, deviceID, artifactPath string) error
	Shutdown(ctx context.Context, platform Platform, deviceID string) error
	Touch(deviceID string)
	Doctor(ctx context.Context) []DoctorCheck
	Close(ctx context.Context) error
}

// UIDriver performs semantic UI automation actions against a booted device.
type UIDriver interface {
	Execute(ctx context.Context, req ActionRequest) (ActionResult, error)
	Doctor(ctx context.Context) DoctorCheck
}

// StreamHub supervises the live device preview streaming server.
type StreamHub interface {
	EnsureRunning(ctx context.Context) (baseURL string, token string, err error)
	PreviewURL(ctx context.Context, device Device) (string, error)
	Stop(ctx context.Context) error
	Doctor(ctx context.Context) DoctorCheck
}

// ArtifactStore manages sandboxed, temporary application artifacts on disk.
type ArtifactStore interface {
	Save(filename string, r io.Reader) (Artifact, error)
	Get(id string) (Artifact, error)
	Delete(id string) error
	Close() error
}
