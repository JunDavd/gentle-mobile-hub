package domain

import (
	"fmt"
	"strings"
	"time"
)

// Platform identifies a target mobile platform.
type Platform string

const (
	PlatformAndroid Platform = "android"
	PlatformIOS     Platform = "ios"
)

// Valid reports whether p is a supported mobile platform.
func (p Platform) Valid() bool {
	return p == PlatformAndroid || p == PlatformIOS
}

// ParsePlatform normalizes and validates a platform identifier.
func ParsePlatform(raw string) (Platform, error) {
	switch Platform(strings.ToLower(strings.TrimSpace(raw))) {
	case PlatformAndroid:
		return PlatformAndroid, nil
	case PlatformIOS:
		return PlatformIOS, nil
	default:
		return "", fmt.Errorf("%w: %q", ErrUnsupportedPlatform, raw)
	}
}

// DeviceState describes the current lifecycle state of a simulator or emulator.
type DeviceState string

const (
	StateShutdown DeviceState = "shutdown"
	StateBooting  DeviceState = "booting"
	StateBooted   DeviceState = "booted"
	StateUnknown  DeviceState = "unknown"
)

// Device describes a simulator or emulator managed by a provider.
type Device struct {
	ID        string      `json:"id"`
	Name      string      `json:"name"`
	Platform  Platform    `json:"platform"`
	State     DeviceState `json:"state"`
	OSVersion string      `json:"osVersion,omitempty"`
}

// BootResult holds the booted device metadata along with streaming preview info.
type BootResult struct {
	Device     Device `json:"device"`
	PreviewURL string `json:"previewUrl,omitempty"`
	StreamPort int    `json:"streamPort,omitempty"`
}

// ActionKind enumerates semantic UI actions supported by UIDriver.
type ActionKind string

const (
	ActionSnapshot   ActionKind = "snapshot"
	ActionPress      ActionKind = "press"
	ActionFill       ActionKind = "fill"
	ActionOpen       ActionKind = "open"
	ActionScreenshot ActionKind = "screenshot"
	ActionLogs       ActionKind = "logs"
)

// Valid reports whether a is a recognized semantic UI action kind.
func (a ActionKind) Valid() bool {
	switch a {
	case ActionSnapshot, ActionPress, ActionFill, ActionOpen, ActionScreenshot, ActionLogs:
		return true
	default:
		return false
	}
}

// ActionRequest represents a semantic UI operation against a running device.
type ActionRequest struct {
	DeviceID  string        `json:"deviceId"`
	Platform  Platform      `json:"platform"`
	Action    ActionKind    `json:"action"`
	Target    string        `json:"target,omitempty"`
	Text      string        `json:"text,omitempty"`
	PackageID string        `json:"packageId,omitempty"`
	Timeout   time.Duration `json:"timeout,omitempty"`
}

// ActionResult carries the text or image output of a UI action.
type ActionResult struct {
	Output   string `json:"output,omitempty"`
	ImagePNG []byte `json:"imagePng,omitempty"`
	MIMEType string `json:"mimeType,omitempty"`
}

// Artifact represents a staged application binary (.apk, .ipa, .zip).
type Artifact struct {
	ID        string    `json:"id"`
	Filename  string    `json:"filename"`
	Path      string    `json:"-"`
	SizeBytes int64     `json:"sizeBytes"`
	CreatedAt time.Time `json:"createdAt"`
}

// DoctorCheck describes a single prerequisite health check result.
type DoctorCheck struct {
	Name     string `json:"name"`
	OK       bool   `json:"ok"`
	Detail   string `json:"detail,omitempty"`
	Required bool   `json:"required"`
}
