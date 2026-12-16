package execx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/JunDavd/gentle-mobile-hub/internal/domain"
)

// DefaultMaxOutputBytes caps captured stdout and stderr per command at 2 MiB.
const DefaultMaxOutputBytes = 2 * 1024 * 1024

// OSRunner executes OS commands via exec.CommandContext without shell interpolation.
type OSRunner struct {
	MaxOutputBytes int
}

var _ domain.CommandRunner = (*OSRunner)(nil)

// NewOSRunner creates an OSRunner with DefaultMaxOutputBytes.
func NewOSRunner() *OSRunner {
	return &OSRunner{MaxOutputBytes: DefaultMaxOutputBytes}
}

// NewOSRunnerWithLimit creates an OSRunner with a custom per-stream output byte cap.
func NewOSRunnerWithLimit(maxOutputBytes int) *OSRunner {
	if maxOutputBytes <= 0 {
		maxOutputBytes = DefaultMaxOutputBytes
	}
	return &OSRunner{MaxOutputBytes: maxOutputBytes}
}

// Run executes name with args using the current process environment.
func (r *OSRunner) Run(ctx context.Context, name string, args ...string) (domain.CommandResult, error) {
	return r.RunWithEnv(ctx, nil, name, args...)
}

// RunWithEnv executes name with args and additional environment overrides.
func (r *OSRunner) RunWithEnv(ctx context.Context, env []string, name string, args ...string) (domain.CommandResult, error) {
	if ctx == nil {
		return domain.CommandResult{ExitCode: -1}, fmt.Errorf("%w: context is required", domain.ErrInvalidInput)
	}
	if strings.TrimSpace(name) == "" {
		return domain.CommandResult{ExitCode: -1}, fmt.Errorf("%w: command name is required", domain.ErrInvalidInput)
	}

	limit := r.MaxOutputBytes
	if limit <= 0 {
		limit = DefaultMaxOutputBytes
	}

	cmd := exec.CommandContext(ctx, name, args...)
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}

	stdout := &limitedBuffer{limit: limit}
	stderr := &limitedBuffer{limit: limit}
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	err := cmd.Run()
	res := domain.CommandResult{
		Stdout: stdout.buf.String(),
		Stderr: stderr.buf.String(),
	}
	if err == nil {
		res.ExitCode = 0
		return res, nil
	}

	ctxErr := ctx.Err()
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		res.ExitCode = exitErr.ExitCode()
		if ctxErr != nil {
			return res, fmt.Errorf("exec %q: %w: %w", name, ctxErr, err)
		}
		return res, err
	}

	res.ExitCode = -1
	if ctxErr != nil {
		return res, fmt.Errorf("exec %q: %w: %w", name, ctxErr, err)
	}
	if errors.Is(err, exec.ErrNotFound) {
		return res, fmt.Errorf("%w: %s: %w", domain.ErrToolUnavailable, name, err)
	}
	return res, err
}

// LookPath resolves an executable on PATH.
func (r *OSRunner) LookPath(name string) (string, error) {
	if strings.TrimSpace(name) == "" {
		return "", fmt.Errorf("%w: command name is required", domain.ErrInvalidInput)
	}
	path, err := exec.LookPath(name)
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return "", fmt.Errorf("%w: %s: %w", domain.ErrToolUnavailable, name, err)
		}
		return "", err
	}
	return path, nil
}

// limitedBuffer stores up to limit bytes and discards any excess without returning
// a write error so child processes never stall or fail with broken pipes.
type limitedBuffer struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.limit <= 0 {
		return len(p), nil
	}
	remaining := b.limit - b.buf.Len()
	if remaining <= 0 {
		b.truncated = true
		return len(p), nil
	}
	if len(p) > remaining {
		_, _ = b.buf.Write(p[:remaining])
		b.truncated = true
		return len(p), nil
	}
	_, _ = b.buf.Write(p)
	return len(p), nil
}
