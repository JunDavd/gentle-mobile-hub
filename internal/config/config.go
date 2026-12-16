package config

import (
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/JunDavd/gentle-mobile-hub/internal/domain"
)

const (
	DefaultAddr          = "127.0.0.1:8787"
	DefaultIdleTTL       = 30 * time.Minute
	DefaultHubPort       = 3400
	DefaultMaxArtifactMB = int64(512)
)

// Config holds runtime configuration for gentle-mobile-hub.
type Config struct {
	Addr          string
	Token         string
	BootTimeout   time.Duration
	IdleTTL       time.Duration
	PublicHost    string
	HubPort       int
	ArtifactDir   string
	MaxArtifactMB int64
	AndroidHome   string
}

// Defaults returns the default configuration values.
// ArtifactDir defaults to empty so the artifact store creates a private
// per-run directory via os.MkdirTemp and removes it on Close.
func Defaults() Config {
	return Config{
		Addr:          DefaultAddr,
		BootTimeout:   3 * time.Minute,
		IdleTTL:       DefaultIdleTTL,
		HubPort:       DefaultHubPort,
		MaxArtifactMB: DefaultMaxArtifactMB,
	}
}

// Load reads configuration from process environment variables and validates it.
func Load() (Config, error) {
	return LoadFrom(os.LookupEnv)
}

// LoadFrom reads configuration using lookup and validates all invariants.
func LoadFrom(lookup func(string) (string, bool)) (Config, error) {
	cfg := Defaults()
	if lookup == nil {
		return cfg, cfg.Validate()
	}

	if v, ok := lookupTrimmed(lookup, "GENTLE_MOBILE_ADDR"); ok {
		cfg.Addr = v
	}
	if v, ok := lookup("GENTLE_MOBILE_TOKEN"); ok {
		cfg.Token = strings.TrimSpace(v)
	}
	if v, ok := lookupTrimmed(lookup, "GENTLE_MOBILE_BOOT_TIMEOUT"); ok {
		d, err := time.ParseDuration(v)
		if err != nil {
			return Config{}, fmt.Errorf("%w: invalid GENTLE_MOBILE_BOOT_TIMEOUT %q: %v", domain.ErrInvalidInput, v, err)
		}
		cfg.BootTimeout = d
	}
	if v, ok := lookupTrimmed(lookup, "GENTLE_MOBILE_IDLE_TTL"); ok {
		d, err := time.ParseDuration(v)
		if err != nil {
			return Config{}, fmt.Errorf("%w: invalid GENTLE_MOBILE_IDLE_TTL %q: %v", domain.ErrInvalidInput, v, err)
		}
		cfg.IdleTTL = d
	}
	if v, ok := lookupTrimmed(lookup, "GENTLE_MOBILE_PUBLIC_HOST"); ok {
		cfg.PublicHost = v
	}
	if v, ok := lookupTrimmed(lookup, "GENTLE_MOBILE_HUB_PORT"); ok {
		p, err := strconv.Atoi(v)
		if err != nil {
			return Config{}, fmt.Errorf("%w: invalid GENTLE_MOBILE_HUB_PORT %q: %v", domain.ErrInvalidInput, v, err)
		}
		cfg.HubPort = p
	}
	if v, ok := lookupTrimmed(lookup, "GENTLE_MOBILE_ARTIFACT_DIR"); ok {
		cfg.ArtifactDir = v
	}
	if v, ok := lookupTrimmed(lookup, "GENTLE_MOBILE_MAX_ARTIFACT_MB"); ok {
		mb, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return Config{}, fmt.Errorf("%w: invalid GENTLE_MOBILE_MAX_ARTIFACT_MB %q: %v", domain.ErrInvalidInput, v, err)
		}
		cfg.MaxArtifactMB = mb
	}
	if v, ok := lookupTrimmed(lookup, "GENTLE_MOBILE_ANDROID_HOME"); ok {
		cfg.AndroidHome = v
	}

	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Validate verifies all configuration invariants.
func (c Config) Validate() error {
	host, portStr, err := net.SplitHostPort(strings.TrimSpace(c.Addr))
	if err != nil {
		return fmt.Errorf("%w: invalid GENTLE_MOBILE_ADDR %q: %v", domain.ErrInvalidInput, c.Addr, err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 0 || port > 65535 {
		return fmt.Errorf("%w: invalid port in GENTLE_MOBILE_ADDR %q", domain.ErrInvalidInput, c.Addr)
	}

	if !isLoopbackHost(host) && strings.TrimSpace(c.Token) == "" {
		return fmt.Errorf(
			"%w: GENTLE_MOBILE_TOKEN is required when GENTLE_MOBILE_ADDR (%q) binds outside loopback (127.0.0.1, localhost, [::1])",
			domain.ErrInvalidInput,
			c.Addr,
		)
	}

	if c.BootTimeout <= 0 {
		return fmt.Errorf("%w: GENTLE_MOBILE_BOOT_TIMEOUT must be positive", domain.ErrInvalidInput)
	}
	if c.IdleTTL <= 0 {
		return fmt.Errorf("%w: GENTLE_MOBILE_IDLE_TTL must be positive, got %v", domain.ErrInvalidInput, c.IdleTTL)
	}
	if c.MaxArtifactMB <= 0 {
		return fmt.Errorf("%w: GENTLE_MOBILE_MAX_ARTIFACT_MB must be positive, got %d", domain.ErrInvalidInput, c.MaxArtifactMB)
	}
	if c.HubPort <= 0 || c.HubPort > 65535 {
		return fmt.Errorf("%w: GENTLE_MOBILE_HUB_PORT must be between 1 and 65535, got %d", domain.ErrInvalidInput, c.HubPort)
	}

	return nil
}

// IsLoopback reports whether the configured Addr binds strictly to a loopback host.
func (c Config) IsLoopback() bool {
	return IsLoopbackAddr(c.Addr)
}

// IsLoopbackAddr reports whether addr has a loopback host (127.0.0.1, localhost, or [::1]).
func IsLoopbackAddr(addr string) bool {
	host, _, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		return false
	}
	return isLoopbackHost(host)
}

// MaxArtifactBytes returns the maximum allowed artifact size in bytes.
func (c Config) MaxArtifactBytes() int64 {
	return c.MaxArtifactMB * 1024 * 1024
}

func isLoopbackHost(host string) bool {
	return host == "127.0.0.1" || host == "::1" || strings.EqualFold(host, "localhost")
}

func lookupTrimmed(lookup func(string) (string, bool), key string) (string, bool) {
	v, ok := lookup(key)
	if !ok {
		return "", false
	}
	v = strings.TrimSpace(v)
	if v == "" {
		return "", false
	}
	return v, true
}
