package config

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/JunDavd/gentle-mobile-hub/internal/domain"
)

func mapLookup(values map[string]string) func(string) (string, bool) {
	return func(key string) (string, bool) {
		v, ok := values[key]
		return v, ok
	}
}

func TestLoadFromDefaults(t *testing.T) {
	cfg, err := LoadFrom(mapLookup(nil))
	if err != nil {
		t.Fatalf("LoadFrom(empty) unexpected error: %v", err)
	}

	if cfg.Addr != DefaultAddr {
		t.Errorf("Addr = %q, want %q", cfg.Addr, DefaultAddr)
	}
	if cfg.Token != "" {
		t.Errorf("Token = %q, want empty", cfg.Token)
	}
	if cfg.BootTimeout != 3*time.Minute {
		t.Fatalf("default boot timeout: %v", cfg.BootTimeout)
	}
	if cfg.IdleTTL != DefaultIdleTTL {
		t.Errorf("IdleTTL = %v, want %v", cfg.IdleTTL, DefaultIdleTTL)
	}
	if cfg.PublicHost != "" {
		t.Errorf("PublicHost = %q, want empty", cfg.PublicHost)
	}
	if cfg.HubPort != DefaultHubPort {
		t.Errorf("HubPort = %d, want %d", cfg.HubPort, DefaultHubPort)
	}
	if cfg.MaxArtifactMB != DefaultMaxArtifactMB {
		t.Errorf("MaxArtifactMB = %d, want %d", cfg.MaxArtifactMB, DefaultMaxArtifactMB)
	}
	if cfg.MaxArtifactBytes() != DefaultMaxArtifactMB*1024*1024 {
		t.Errorf("MaxArtifactBytes() = %d, want %d", cfg.MaxArtifactBytes(), DefaultMaxArtifactMB*1024*1024)
	}
	if !cfg.IsLoopback() {
		t.Errorf("IsLoopback() = false for default addr %q, want true", cfg.Addr)
	}
	if cfg.ArtifactDir != "" {
		t.Errorf("ArtifactDir = %q, want empty default so ArtifactStore uses private MkdirTemp", cfg.ArtifactDir)
	}
}

func TestLoadFromOverrides(t *testing.T) {
	artifactDir := filepath.Join(t.TempDir(), "artifacts")
	androidHome := filepath.Join(t.TempDir(), "android-sdk")

	env := map[string]string{
		"GENTLE_MOBILE_ADDR":            "0.0.0.0:9090",
		"GENTLE_MOBILE_TOKEN":           "super-secret-token",
		"GENTLE_MOBILE_IDLE_TTL":        "45m",
		"GENTLE_MOBILE_BOOT_TIMEOUT":    "42s",
		"GENTLE_MOBILE_PUBLIC_HOST":     "mac-studio.tail1234.ts.net",
		"GENTLE_MOBILE_HUB_PORT":        "3555",
		"GENTLE_MOBILE_ARTIFACT_DIR":    artifactDir,
		"GENTLE_MOBILE_MAX_ARTIFACT_MB": "1024",
		"GENTLE_MOBILE_ANDROID_HOME":    androidHome,
	}

	cfg, err := LoadFrom(mapLookup(env))
	if err != nil {
		t.Fatalf("LoadFrom(overrides) unexpected error: %v", err)
	}

	if cfg.Addr != "0.0.0.0:9090" {
		t.Errorf("Addr = %q, want %q", cfg.Addr, "0.0.0.0:9090")
	}
	if cfg.Token != "super-secret-token" {
		t.Errorf("Token = %q, want %q", cfg.Token, "super-secret-token")
	}
	if cfg.BootTimeout != 42*time.Second {
		t.Fatalf("boot timeout: %v", cfg.BootTimeout)
	}
	if cfg.IdleTTL != 45*time.Minute {
		t.Errorf("IdleTTL = %v, want %v", cfg.IdleTTL, 45*time.Minute)
	}
	if cfg.PublicHost != "mac-studio.tail1234.ts.net" {
		t.Errorf("PublicHost = %q, want %q", cfg.PublicHost, "mac-studio.tail1234.ts.net")
	}
	if cfg.HubPort != 3555 {
		t.Errorf("HubPort = %d, want %d", cfg.HubPort, 3555)
	}
	if cfg.ArtifactDir != artifactDir {
		t.Errorf("ArtifactDir = %q, want %q", cfg.ArtifactDir, artifactDir)
	}
	if cfg.MaxArtifactMB != 1024 {
		t.Errorf("MaxArtifactMB = %d, want %d", cfg.MaxArtifactMB, 1024)
	}
	if cfg.AndroidHome != androidHome {
		t.Errorf("AndroidHome = %q, want %q", cfg.AndroidHome, androidHome)
	}
	if cfg.IsLoopback() {
		t.Errorf("IsLoopback() = true for %q, want false", cfg.Addr)
	}
}

func TestConfigValidateLoopbackAndToken(t *testing.T) {
	tests := []struct {
		name    string
		addr    string
		token   string
		wantErr bool
	}{
		{name: "ipv4 loopback without token allowed", addr: "127.0.0.1:8787", token: "", wantErr: false},
		{name: "localhost without token allowed", addr: "localhost:8787", token: "", wantErr: false},
		{name: "LOCALHOST case-insensitive without token allowed", addr: "LOCALHOST:8787", token: "", wantErr: false},
		{name: "ipv6 loopback without token allowed", addr: "[::1]:8787", token: "", wantErr: false},
		{name: "all interfaces empty host without token rejected", addr: ":8787", token: "", wantErr: true},
		{name: "0.0.0.0 without token rejected", addr: "0.0.0.0:8787", token: "", wantErr: true},
		{name: "ipv6 wildcard without token rejected", addr: "[::]:8787", token: "", wantErr: true},
		{name: "tailscale IP without token rejected", addr: "100.64.0.10:8787", token: "", wantErr: true},
		{name: "non-loopback with whitespace token rejected", addr: "0.0.0.0:8787", token: "   ", wantErr: true},
		{name: "non-loopback with token allowed", addr: "0.0.0.0:8787", token: "tok-123", wantErr: false},
		{name: "tailscale IP with token allowed", addr: "100.64.0.10:8787", token: "tok-123", wantErr: false},
		{name: "empty host with token allowed", addr: ":8787", token: "tok-123", wantErr: false},
		{name: "malformed addr missing port rejected", addr: "127.0.0.1", token: "tok-123", wantErr: true},
		{name: "invalid port out of range rejected", addr: "127.0.0.1:70000", token: "", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := Defaults()
			cfg.Addr = tt.addr
			cfg.Token = tt.token

			err := cfg.Validate()
			if tt.wantErr {
				if !errors.Is(err, domain.ErrInvalidInput) {
					t.Fatalf("Validate() error = %v, want %v", err, domain.ErrInvalidInput)
				}
				return
			}
			if err != nil {
				t.Fatalf("Validate() unexpected error: %v", err)
			}
		})
	}
}

func TestConfigValidateDurationsAndSizes(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(*Config)
		wantErr bool
	}{
		{
			name:    "zero idle ttl rejected",
			mutate:  func(c *Config) { c.IdleTTL = 0 },
			wantErr: true,
		},
		{
			name:    "negative idle ttl rejected",
			mutate:  func(c *Config) { c.IdleTTL = -5 * time.Minute },
			wantErr: true,
		},
		{
			name:    "zero max artifact MB rejected",
			mutate:  func(c *Config) { c.MaxArtifactMB = 0 },
			wantErr: true,
		},
		{
			name:    "negative max artifact MB rejected",
			mutate:  func(c *Config) { c.MaxArtifactMB = -1 },
			wantErr: true,
		},
		{
			name:    "zero hub port rejected",
			mutate:  func(c *Config) { c.HubPort = 0 },
			wantErr: true,
		},
		{
			name:    "hub port above 65535 rejected",
			mutate:  func(c *Config) { c.HubPort = 65536 },
			wantErr: true,
		},
		{
			name:    "valid minimal positive values accepted",
			mutate:  func(c *Config) { c.IdleTTL = time.Second; c.MaxArtifactMB = 1; c.HubPort = 1 },
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := Defaults()
			tt.mutate(&cfg)

			err := cfg.Validate()
			if tt.wantErr {
				if !errors.Is(err, domain.ErrInvalidInput) {
					t.Fatalf("Validate() error = %v, want %v", err, domain.ErrInvalidInput)
				}
				return
			}
			if err != nil {
				t.Fatalf("Validate() unexpected error: %v", err)
			}
		})
	}
}

func TestLoadFromInvalidEnvParsing(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
	}{
		{name: "invalid boot timeout", env: map[string]string{"GENTLE_MOBILE_BOOT_TIMEOUT": "no"}},
		{name: "zero boot timeout", env: map[string]string{"GENTLE_MOBILE_BOOT_TIMEOUT": "0s"}},
		{name: "invalid idle ttl string", env: map[string]string{"GENTLE_MOBILE_IDLE_TTL": "not-a-duration"}},
		{name: "negative idle ttl env", env: map[string]string{"GENTLE_MOBILE_IDLE_TTL": "-10m"}},
		{name: "invalid hub port string", env: map[string]string{"GENTLE_MOBILE_HUB_PORT": "abc"}},
		{name: "invalid max artifact MB string", env: map[string]string{"GENTLE_MOBILE_MAX_ARTIFACT_MB": "big"}},
		{name: "non-loopback addr without token via env", env: map[string]string{"GENTLE_MOBILE_ADDR": "0.0.0.0:8787"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := LoadFrom(mapLookup(tt.env))
			if !errors.Is(err, domain.ErrInvalidInput) {
				t.Fatalf("LoadFrom(%v) error = %v, want %v", tt.env, err, domain.ErrInvalidInput)
			}
		})
	}
}

func TestLoadReadsProcessEnv(t *testing.T) {
	t.Setenv("GENTLE_MOBILE_ADDR", "127.0.0.1:8899")
	t.Setenv("GENTLE_MOBILE_TOKEN", "env-token")
	t.Setenv("GENTLE_MOBILE_IDLE_TTL", "15m")
	t.Setenv("GENTLE_MOBILE_HUB_PORT", "3456")
	t.Setenv("GENTLE_MOBILE_MAX_ARTIFACT_MB", "256")
	t.Setenv("GENTLE_MOBILE_PUBLIC_HOST", "box.ts.net")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() unexpected error: %v", err)
	}
	if cfg.Addr != "127.0.0.1:8899" || cfg.Token != "env-token" || cfg.IdleTTL != 15*time.Minute || cfg.HubPort != 3456 || cfg.MaxArtifactMB != 256 || cfg.PublicHost != "box.ts.net" {
		t.Fatalf("Load() returned unexpected config: %+v", cfg)
	}
}
