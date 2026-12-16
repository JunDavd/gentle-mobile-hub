package domain

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestParsePlatform(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    Platform
		wantErr error
	}{
		{name: "android lowercase", input: "android", want: PlatformAndroid},
		{name: "ios uppercase with spaces", input: "  IOS ", want: PlatformIOS},
		{name: "unsupported platform", input: "windows", wantErr: ErrUnsupportedPlatform},
		{name: "empty platform", input: "", wantErr: ErrUnsupportedPlatform},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParsePlatform(tt.input)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("ParsePlatform(%q) error = %v, want %v", tt.input, err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParsePlatform(%q) unexpected error: %v", tt.input, err)
			}
			if got != tt.want || !got.Valid() {
				t.Fatalf("ParsePlatform(%q) = %q (valid=%v), want %q", tt.input, got, got.Valid(), tt.want)
			}
		})
	}
}

func TestActionKindValid(t *testing.T) {
	tests := []struct {
		name string
		kind ActionKind
		want bool
	}{
		{name: "snapshot", kind: ActionSnapshot, want: true},
		{name: "press", kind: ActionPress, want: true},
		{name: "fill", kind: ActionFill, want: true},
		{name: "open", kind: ActionOpen, want: true},
		{name: "screenshot", kind: ActionScreenshot, want: true},
		{name: "logs", kind: ActionLogs, want: true},
		{name: "unknown action", kind: ActionKind("reboot"), want: false},
		{name: "empty action", kind: ActionKind(""), want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.kind.Valid(); got != tt.want {
				t.Fatalf("ActionKind(%q).Valid() = %v, want %v", tt.kind, got, tt.want)
			}
		})
	}
}

func TestArtifactJSONOmitsLocalPath(t *testing.T) {
	art := Artifact{
		ID:        "abc123",
		Filename:  "app.apk",
		Path:      "/var/tmp/secret/abc123.apk",
		SizeBytes: 1024,
	}

	raw, err := json.Marshal(art)
	if err != nil {
		t.Fatalf("json.Marshal(Artifact) error: %v", err)
	}
	if strings.Contains(string(raw), "/var/tmp/secret") {
		t.Fatalf("serialized Artifact leaked local path: %s", string(raw))
	}
}
