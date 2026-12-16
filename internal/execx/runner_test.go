package execx

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/JunDavd/gentle-mobile-hub/internal/domain"
)

// TestHelperProcess is invoked as a subprocess by OSRunner tests so tests remain
// deterministic and cross-platform without relying on external shell binaries.
func TestHelperProcess(t *testing.T) {
	if os.Getenv("GENTLE_MOBILE_TEST_HELPER") != "1" {
		return
	}

	args := os.Args
	sep := -1
	for i, a := range args {
		if a == "--" {
			sep = i
			break
		}
	}
	if sep == -1 || sep+1 >= len(args) {
		os.Exit(2)
	}

	mode := args[sep+1]
	rest := args[sep+2:]

	switch mode {
	case "echo":
		fmt.Fprint(os.Stdout, strings.Join(rest, "|"))
		fmt.Fprint(os.Stderr, "err:"+strings.Join(rest, "|"))
		os.Exit(0)
	case "exit":
		code := 1
		if len(rest) > 0 {
			if parsed, err := strconv.Atoi(rest[0]); err == nil {
				code = parsed
			}
		}
		fmt.Fprint(os.Stdout, "failing-stdout")
		fmt.Fprint(os.Stderr, "failing-stderr")
		os.Exit(code)
	case "sleep":
		d := 5 * time.Second
		if len(rest) > 0 {
			if parsed, err := time.ParseDuration(rest[0]); err == nil {
				d = parsed
			}
		}
		time.Sleep(d)
		os.Exit(0)
	case "env":
		for _, key := range rest {
			fmt.Fprintf(os.Stdout, "%s=%s\n", key, os.Getenv(key))
		}
		os.Exit(0)
	case "flood":
		n := 1024
		if len(rest) > 0 {
			if parsed, err := strconv.Atoi(rest[0]); err == nil {
				n = parsed
			}
		}
		fmt.Fprint(os.Stdout, strings.Repeat("A", n))
		fmt.Fprint(os.Stderr, strings.Repeat("B", n))
		os.Exit(0)
	default:
		os.Exit(3)
	}
}

func helperArgs(mode string, extra ...string) []string {
	args := []string{"-test.run=^TestHelperProcess$", "--", mode}
	return append(args, extra...)
}

func TestOSRunnerNormalExecutionAndNoShellInterpolation(t *testing.T) {
	r := NewOSRunner()
	ctx := context.Background()

	// Shell metacharacters must be passed verbatim as argv elements, never interpreted.
	rawArg := "$(echo injected); && `uname`"
	res, err := r.RunWithEnv(
		ctx,
		[]string{"GENTLE_MOBILE_TEST_HELPER=1"},
		os.Args[0],
		helperArgs("echo", "hello", rawArg)...,
	)
	if err != nil {
		t.Fatalf("RunWithEnv() unexpected error: %v", err)
	}
	if res.ExitCode != 0 {
		t.Errorf("ExitCode = %d, want 0", res.ExitCode)
	}
	wantStdout := "hello|" + rawArg
	if res.Stdout != wantStdout {
		t.Errorf("Stdout = %q, want %q", res.Stdout, wantStdout)
	}
	wantStderr := "err:hello|" + rawArg
	if res.Stderr != wantStderr {
		t.Errorf("Stderr = %q, want %q", res.Stderr, wantStderr)
	}
}

func TestOSRunnerNonZeroExitCode(t *testing.T) {
	r := NewOSRunner()
	ctx := context.Background()

	res, err := r.RunWithEnv(
		ctx,
		[]string{"GENTLE_MOBILE_TEST_HELPER=1"},
		os.Args[0],
		helperArgs("exit", "42")...,
	)
	if err == nil {
		t.Fatalf("expected error for non-zero exit code, got nil")
	}
	if res.ExitCode != 42 {
		t.Errorf("ExitCode = %d, want 42", res.ExitCode)
	}
	if res.Stdout != "failing-stdout" {
		t.Errorf("Stdout = %q, want %q", res.Stdout, "failing-stdout")
	}
	if res.Stderr != "failing-stderr" {
		t.Errorf("Stderr = %q, want %q", res.Stderr, "failing-stderr")
	}
}

func TestOSRunnerContextTimeoutAndCancel(t *testing.T) {
	r := NewOSRunner()

	t.Run("deadline exceeded", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
		defer cancel()

		_, err := r.RunWithEnv(
			ctx,
			[]string{"GENTLE_MOBILE_TEST_HELPER=1"},
			os.Args[0],
			helperArgs("sleep", "5s")...,
		)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("RunWithEnv() error = %v, want %v", err, context.DeadlineExceeded)
		}
	})

	t.Run("explicit cancel", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			time.Sleep(60 * time.Millisecond)
			cancel()
		}()

		_, err := r.RunWithEnv(
			ctx,
			[]string{"GENTLE_MOBILE_TEST_HELPER=1"},
			os.Args[0],
			helperArgs("sleep", "5s")...,
		)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("RunWithEnv() error = %v, want %v", err, context.Canceled)
		}
	})
}

func TestOSRunnerCustomEnv(t *testing.T) {
	t.Setenv("GENTLE_MOBILE_EXISTING_VAR", "from-parent")

	r := NewOSRunner()
	res, err := r.RunWithEnv(
		context.Background(),
		[]string{
			"GENTLE_MOBILE_TEST_HELPER=1",
			"GENTLE_MOBILE_CUSTOM_VAR=override-val",
			"GENTLE_MOBILE_EXISTING_VAR=overridden-by-child",
		},
		os.Args[0],
		helperArgs("env", "GENTLE_MOBILE_CUSTOM_VAR", "GENTLE_MOBILE_EXISTING_VAR")...,
	)
	if err != nil {
		t.Fatalf("RunWithEnv() unexpected error: %v", err)
	}
	want := "GENTLE_MOBILE_CUSTOM_VAR=override-val\nGENTLE_MOBILE_EXISTING_VAR=overridden-by-child\n"
	if res.Stdout != want {
		t.Errorf("Stdout = %q, want %q", res.Stdout, want)
	}
}

func TestOSRunnerOutputCapping(t *testing.T) {
	const capBytes = 64
	r := NewOSRunnerWithLimit(capBytes)

	res, err := r.RunWithEnv(
		context.Background(),
		[]string{"GENTLE_MOBILE_TEST_HELPER=1"},
		os.Args[0],
		helperArgs("flood", "4096")...,
	)
	if err != nil {
		t.Fatalf("RunWithEnv() with capped output unexpected error: %v", err)
	}
	if res.ExitCode != 0 {
		t.Errorf("ExitCode = %d, want 0", res.ExitCode)
	}
	if len(res.Stdout) != capBytes {
		t.Errorf("len(Stdout) = %d, want %d", len(res.Stdout), capBytes)
	}
	if len(res.Stderr) != capBytes {
		t.Errorf("len(Stderr) = %d, want %d", len(res.Stderr), capBytes)
	}
	if res.Stdout != strings.Repeat("A", capBytes) {
		t.Errorf("Stdout = %q, want %d 'A's", res.Stdout, capBytes)
	}
	if res.Stderr != strings.Repeat("B", capBytes) {
		t.Errorf("Stderr = %q, want %d 'B's", res.Stderr, capBytes)
	}
}

func TestOSRunnerValidationAndLookPath(t *testing.T) {
	r := NewOSRunner()

	t.Run("empty command name rejected", func(t *testing.T) {
		_, err := r.Run(context.Background(), "")
		if !errors.Is(err, domain.ErrInvalidInput) {
			t.Fatalf("Run(\"\") error = %v, want %v", err, domain.ErrInvalidInput)
		}
	})

	t.Run("missing binary returns ErrToolUnavailable", func(t *testing.T) {
		const bogus = "gentle-mobile-hub-definitely-nonexistent-binary-999999"
		res, err := r.Run(context.Background(), bogus)
		if !errors.Is(err, domain.ErrToolUnavailable) {
			t.Fatalf("Run(%q) error = %v, want %v", bogus, err, domain.ErrToolUnavailable)
		}
		if res.ExitCode != -1 {
			t.Errorf("ExitCode = %d, want -1", res.ExitCode)
		}

		_, err = r.LookPath(bogus)
		if !errors.Is(err, domain.ErrToolUnavailable) {
			t.Fatalf("LookPath(%q) error = %v, want %v", bogus, err, domain.ErrToolUnavailable)
		}
	})

	t.Run("existing binary found via LookPath", func(t *testing.T) {
		path, err := r.LookPath("go")
		if err != nil {
			t.Fatalf("LookPath(\"go\") unexpected error: %v", err)
		}
		if path == "" {
			t.Fatalf("LookPath(\"go\") returned empty path")
		}
	})
}
