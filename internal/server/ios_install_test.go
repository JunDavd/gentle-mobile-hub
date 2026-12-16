package server

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/JunDavd/gentle-mobile-hub/internal/domain"
	"github.com/JunDavd/gentle-mobile-hub/internal/provider/ios"
)

type installRunner struct {
	domain.CommandRunner
	platform string
}

func (r installRunner) Run(_ context.Context, name string, args ...string) (domain.CommandResult, error) {
	if name == "/usr/bin/plutil" {
		return domain.CommandResult{Stdout: r.platform}, nil
	}
	return domain.CommandResult{Stderr: "Insufficient disk space: /tmp/A.app"}, errors.New("exit status 1")
}
func TestIOSInstallDiagnostics(t *testing.T) {
	for _, tt := range []struct{ platform, want string }{{"iPhoneOS", "simulator"}, {"iPhoneSimulator", "insufficient disk space"}} {
		t.Run(tt.platform, func(t *testing.T) {
			p := ios.New(installRunner{platform: tt.platform}, ios.Options{GOOS: "darwin"})
			err := formatToolError(p.Install(t.Context(), "ID", "/tmp/A.app"))
			if err == nil || !strings.Contains(strings.ToLower(err.Error()), tt.want) || strings.Contains(err.Error(), "/tmp/") {
				t.Fatalf("client error = %v, want %q without host paths", err, tt.want)
			}
		})
	}
}
