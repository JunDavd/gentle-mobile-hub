package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/JunDavd/gentle-mobile-hub/internal/artifacts"
	"github.com/JunDavd/gentle-mobile-hub/internal/config"
	"github.com/JunDavd/gentle-mobile-hub/internal/domain"
	"github.com/JunDavd/gentle-mobile-hub/internal/driver/agentdevice"
	"github.com/JunDavd/gentle-mobile-hub/internal/execx"
	"github.com/JunDavd/gentle-mobile-hub/internal/provider"
	"github.com/JunDavd/gentle-mobile-hub/internal/provider/android"
	"github.com/JunDavd/gentle-mobile-hub/internal/provider/ios"
	"github.com/JunDavd/gentle-mobile-hub/internal/server"
	"github.com/JunDavd/gentle-mobile-hub/internal/stream/expohub"
)

const (
	defaultReadHeaderTimeout = 10 * time.Second
	defaultShutdownTimeout   = 10 * time.Second
)

// version is overridden at build time via -ldflags "-X main.version=...".
var version = "0.1.0-dev"

type cliDeps struct {
	runner domain.CommandRunner
	goos   string
	goarch string
	stat   func(string) bool
	exists func(string) bool
}

func defaultDeps() cliDeps {
	return cliDeps{
		runner: execx.NewOSRunner(),
		goos:   runtime.GOOS,
		goarch: runtime.GOARCH,
	}
}

type doctorCheckOutput struct {
	Name     string `json:"name"`
	Status   string `json:"status"`
	OK       bool   `json:"ok"`
	Required bool   `json:"required"`
	Detail   string `json:"detail,omitempty"`
}

type doctorReport struct {
	Version        string              `json:"version"`
	OS             string              `json:"os"`
	Arch           string              `json:"arch"`
	Ready          bool                `json:"ready"`
	AndroidUsable  bool                `json:"androidUsable"`
	IOSUsable      bool                `json:"iosUsable"`
	AndroidPreview bool                `json:"androidPreview"`
	IOSPreview     bool                `json:"iosPreview"`
	Automation     bool                `json:"automation"`
	Checks         []doctorCheckOutput `json:"checks"`
	Guidance       []string            `json:"guidance,omitempty"`
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	os.Exit(run(ctx, os.Args[1:], os.Getenv, os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, env func(string) string, stdout, stderr io.Writer) int {
	return runWithDeps(ctx, args, env, stdout, stderr, defaultDeps())
}

func runWithDeps(
	ctx context.Context,
	args []string,
	env func(string) string,
	stdout, stderr io.Writer,
	deps cliDeps,
) int {
	if env == nil {
		env = func(string) string { return "" }
	}
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	if deps.runner == nil {
		deps.runner = execx.NewOSRunner()
	}
	if deps.goos == "" {
		deps.goos = runtime.GOOS
	}
	if deps.goarch == "" {
		deps.goarch = runtime.GOARCH
	}

	if len(args) == 0 {
		printUsage(stdout)
		return 0
	}

	switch args[0] {
	case "help", "-h", "--help":
		printUsage(stdout)
		return 0
	case "version":
		return runVersion(args[1:], stdout, stderr, deps)
	case "doctor":
		return runDoctor(ctx, args[1:], env, stdout, stderr, deps)
	case "serve":
		return runServe(ctx, args[1:], env, stdout, stderr, deps)
	default:
		fmt.Fprintf(stderr, "error: unknown command %q\n\n", args[0])
		printUsage(stderr)
		return 2
	}
}

func printUsage(w io.Writer) {
	fmt.Fprintf(w, `gentle-mobile-hub %s — Remote iOS Simulator & Android Emulator hub for Gentle Shell

Usage:
  gentle-mobile-hub <command> [flags]

Commands:
  serve     Start the MCP Streamable HTTP server and artifact upload API
  doctor    Check base platforms, preview (expo-device-hub; Android also needs ffmpeg), and automation (agent-device)
  version   Print build version and target platform
  help      Show this help message

Run "gentle-mobile-hub <command> --help" for command-specific flags.
`, version)
}

func runVersion(args []string, stdout, stderr io.Writer, deps cliDeps) int {
	fs := flag.NewFlagSet("version", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "error: unexpected arguments for version: %s\n", strings.Join(fs.Args(), " "))
		return 2
	}
	fmt.Fprintf(stdout, "gentle-mobile-hub %s (%s/%s)\n", version, deps.goos, deps.goarch)
	return 0
}

func runDoctor(
	ctx context.Context,
	args []string,
	env func(string) string,
	stdout, stderr io.Writer,
	deps cliDeps,
) int {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprint(stderr, `Usage: gentle-mobile-hub doctor [flags]

Exit 0 requires one platform with preview and automation; otherwise exit 1.
  Android: adb and emulator, plus expo-device-hub and ffmpeg for preview
  iOS: xcrun simctl, plus expo-device-hub for preview
  Automation: agent-device on either platform

Flags:
`)
		fs.PrintDefaults()
	}

	var (
		jsonOut     bool
		androidHome string
	)
	fs.BoolVar(&jsonOut, "json", false, "Output diagnostic report as JSON")
	fs.StringVar(&androidHome, "android-home", "", "Override Android SDK root path (env: GENTLE_MOBILE_ANDROID_HOME)")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "error: unexpected arguments for doctor: %s\n", strings.Join(fs.Args(), " "))
		return 2
	}

	overrides := map[string]string{}
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "android-home" {
			overrides["GENTLE_MOBILE_ANDROID_HOME"] = androidHome
		}
	})

	cfg, err := config.LoadFrom(doctorConfigLookup(env, overrides))
	if err != nil {
		fmt.Fprintf(stderr, "error: invalid configuration: %v\n", err)
		return 1
	}

	androidProv := android.New(deps.runner, android.Options{
		AndroidHome: cfg.AndroidHome,
		Env:         env,
		Stat:        deps.stat,
		FileExists:  deps.exists,
	})
	iosProv := ios.New(deps.runner, ios.Options{GOOS: deps.goos})
	streamHub := expohub.New(expohub.Options{
		BindHost:   extractBindHost(cfg.Addr),
		PublicHost: cfg.PublicHost,
		Port:       cfg.HubPort,
		Runner:     deps.runner,
	})
	reg := provider.NewRegistry(provider.RegistryOptions{
		DisableBackgroundReaper: true,
		StreamHub:               streamHub,
	}, androidProv, iosProv)
	uiDriver := agentdevice.New(deps.runner, agentdevice.Options{})

	rawChecks := reg.Doctor(ctx)
	rawChecks = append(rawChecks, uiDriver.Doctor(ctx))

	report := buildDoctorReport(deps.goos, deps.goarch, rawChecks)

	if jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(report); err != nil {
			fmt.Fprintf(stderr, "error: encode doctor JSON: %v\n", err)
			return 1
		}
	} else {
		writeDoctorText(stdout, report)
	}

	if report.Ready {
		return 0
	}
	return 1
}

func buildDoctorReport(goos, goarch string, checks []domain.DoctorCheck) doctorReport {
	out := make([]doctorCheckOutput, 0, len(checks))
	statusByName := make(map[string]bool, len(checks))

	for _, c := range checks {
		statusByName[c.Name] = c.OK
	}

	androidUsable := statusByName["adb"] && statusByName["emulator"]
	iosUsable := statusByName["ios-simctl"]
	androidPreview := androidUsable && statusByName["expo-device-hub"] && statusByName["ffmpeg"]
	iosPreview := iosUsable && statusByName["expo-device-hub"]
	automation := statusByName["agent-device"]

	for _, c := range checks {
		// The base provider does not require ffmpeg, but Android preview does.
		if c.Name == "ffmpeg" {
			c.Required = androidUsable
			if !c.OK {
				c.Detail = "ffmpeg not found on PATH (required for Android preview)"
			}
		}
		out = append(out, doctorCheckOutput{
			Name:     c.Name,
			Status:   doctorStatusLabel(c),
			OK:       c.OK,
			Required: c.Required,
			Detail:   c.Detail,
		})
	}

	var guidance []string
	if !androidUsable && !iosUsable {
		if goos == "darwin" {
			guidance = append(guidance,
				"Install Xcode for iOS Simulators, or install Android SDK (platform-tools + emulator) and set ANDROID_HOME.",
			)
		} else {
			guidance = append(guidance,
				"Install Android SDK (platform-tools + emulator) and set ANDROID_HOME (or pass --android-home), or run gentle-mobile-hub on a macOS host with Xcode for iOS Simulators.",
			)
		}
	}
	if androidUsable && !statusByName["ffmpeg"] {
		guidance = append(guidance, "Install ffmpeg on PATH for Android preview.")
	}
	if !automation {
		guidance = append(guidance, "Install agent-device for semantic UI actions: npm install -g agent-device")
	}
	if !statusByName["expo-device-hub"] {
		guidance = append(guidance, "Install expo-device-hub for live streaming previews: npm install -g expo-device-hub")
	}

	return doctorReport{
		Version:        version,
		OS:             goos,
		Arch:           goarch,
		Ready:          automation && (androidPreview || iosPreview),
		AndroidPreview: androidPreview,
		IOSPreview:     iosPreview,
		Automation:     automation,
		AndroidUsable:  androidUsable,
		IOSUsable:      iosUsable,
		Checks:         out,
		Guidance:       guidance,
	}
}

func doctorStatusLabel(c domain.DoctorCheck) string {
	if c.OK {
		return "OK"
	}
	if c.Required {
		return "MISSING"
	}
	return "INFO"
}

func writeDoctorText(w io.Writer, rep doctorReport) {
	var b strings.Builder
	fmt.Fprintf(&b, "gentle-mobile-hub doctor (%s, %s/%s)\n\n", rep.Version, rep.OS, rep.Arch)

	for _, c := range rep.Checks {
		tag := "[" + c.Status + "]"
		fmt.Fprintf(&b, "  %-9s %-16s %s\n", tag, c.Name, c.Detail)
	}

	fmt.Fprintf(&b, "\nAndroid: base=%t preview=%t\n", rep.AndroidUsable, rep.AndroidPreview)
	fmt.Fprintf(&b, "iOS: base=%t preview=%t\n", rep.IOSUsable, rep.IOSPreview)
	fmt.Fprintf(&b, "Automation: %t\n", rep.Automation)

	var platforms []string
	if rep.AndroidPreview {
		platforms = append(platforms, "android")
	}
	if rep.IOSPreview {
		platforms = append(platforms, "ios")
	}

	b.WriteByte('\n')
	if rep.Ready {
		fmt.Fprintf(&b, "Status: ready (usable platforms: %s)\n", strings.Join(platforms, ", "))
	} else {
		b.WriteString("Status: not ready (requires a platform with preview and automation)\n")
	}

	if len(rep.Guidance) > 0 {
		b.WriteString("\nGuidance:\n")
		for _, g := range rep.Guidance {
			fmt.Fprintf(&b, "  - %s\n", g)
		}
	}

	_, _ = io.WriteString(w, b.String())
}

func runServe(
	ctx context.Context,
	args []string,
	env func(string) string,
	stdout, stderr io.Writer,
	deps cliDeps,
) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintf(stderr, "Usage: gentle-mobile-hub serve [flags]\n\nFlags:\n")
		fs.PrintDefaults()
	}

	var (
		addr          string
		token         string
		idleTTL       string
		publicHost    string
		hubPort       string
		artifactDir   string
		maxArtifactMB string
		androidHome   string
	)
	fs.StringVar(&addr, "addr", "", "HTTP listen address (env: GENTLE_MOBILE_ADDR, default: 127.0.0.1:8787)")
	fs.StringVar(&token, "token", "", "Bearer auth token (env: GENTLE_MOBILE_TOKEN; required when binding outside loopback)")
	fs.StringVar(&idleTTL, "idle-ttl", "", "Idle device shutdown TTL duration (env: GENTLE_MOBILE_IDLE_TTL, default: 30m)")
	fs.StringVar(&publicHost, "public-host", "", "Public hostname for streaming preview URLs (env: GENTLE_MOBILE_PUBLIC_HOST)")
	fs.StringVar(&hubPort, "hub-port", "", "Port for expo-device-hub (env: GENTLE_MOBILE_HUB_PORT, default: 3400)")
	fs.StringVar(&artifactDir, "artifact-dir", "", "Directory for staged artifacts (env: GENTLE_MOBILE_ARTIFACT_DIR)")
	fs.StringVar(&maxArtifactMB, "max-artifact-mb", "", "Max upload artifact size in MiB (env: GENTLE_MOBILE_MAX_ARTIFACT_MB, default: 512)")
	fs.StringVar(&androidHome, "android-home", "", "Android SDK root path (env: GENTLE_MOBILE_ANDROID_HOME)")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "error: unexpected arguments for serve: %s\n", strings.Join(fs.Args(), " "))
		return 2
	}

	overrides := map[string]string{}
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "addr":
			overrides["GENTLE_MOBILE_ADDR"] = addr
		case "token":
			overrides["GENTLE_MOBILE_TOKEN"] = token
		case "idle-ttl":
			overrides["GENTLE_MOBILE_IDLE_TTL"] = idleTTL
		case "public-host":
			overrides["GENTLE_MOBILE_PUBLIC_HOST"] = publicHost
		case "hub-port":
			overrides["GENTLE_MOBILE_HUB_PORT"] = hubPort
		case "artifact-dir":
			overrides["GENTLE_MOBILE_ARTIFACT_DIR"] = artifactDir
		case "max-artifact-mb":
			overrides["GENTLE_MOBILE_MAX_ARTIFACT_MB"] = maxArtifactMB
		case "android-home":
			overrides["GENTLE_MOBILE_ANDROID_HOME"] = androidHome
		}
	})

	cfg, err := config.LoadFrom(overlayLookup(env, overrides))
	if err != nil {
		fmt.Fprintf(stderr, "error: invalid configuration: %v\n", err)
		return 1
	}

	androidProv := android.New(deps.runner, android.Options{
		BootTimeout: cfg.BootTimeout,
		AndroidHome: cfg.AndroidHome,
		Env:         env,
		Stat:        deps.stat,
		FileExists:  deps.exists,
	})
	iosProv := ios.New(deps.runner, ios.Options{GOOS: deps.goos, BootTimeout: cfg.BootTimeout})
	streamHub := expohub.New(expohub.Options{
		BindHost:   extractBindHost(cfg.Addr),
		PublicHost: cfg.PublicHost,
		Port:       cfg.HubPort,
		Runner:     deps.runner,
	})
	reg := provider.NewRegistry(provider.RegistryOptions{
		IdleTTL:   cfg.IdleTTL,
		StreamHub: streamHub,
	}, androidProv, iosProv)

	uiDriver := agentdevice.New(deps.runner, agentdevice.Options{})

	store, err := artifacts.NewStore(cfg.ArtifactDir, cfg.MaxArtifactBytes())
	if err != nil {
		_ = reg.Close(context.Background())
		fmt.Fprintf(stderr, "error: initialize artifact store: %v\n", err)
		return 1
	}

	handler := server.NewHandler(server.Options{
		Version:          version,
		Token:            cfg.Token,
		MaxArtifactBytes: cfg.MaxArtifactBytes(),
		Devices:          reg,
		UI:               uiDriver,
		Artifacts:        store,
	})

	ln, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		_ = store.Close()
		_ = reg.Close(context.Background())
		fmt.Fprintf(stderr, "error: listen on %s: %v\n", cfg.Addr, err)
		return 1
	}

	httpSrv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: defaultReadHeaderTimeout,
	}

	baseURL := "http://" + ln.Addr().String()
	authMode := "disabled (loopback only)"
	if cfg.Token != "" {
		authMode = "bearer (configured)"
	}

	fmt.Fprintf(stdout,
		"gentle-mobile-hub %s listening on %s\n"+
			"  MCP endpoint:       %s/mcp\n"+
			"  Artifacts endpoint: %s/v1/artifacts\n"+
			"  Health endpoint:    %s/healthz\n"+
			"  Auth:               %s\n"+
			"  Idle TTL:           %s\n"+
			"  Stream hub port:    %d\n",
		version, baseURL, baseURL, baseURL, baseURL, authMode, cfg.IdleTTL, cfg.HubPort,
	)

	serveErrCh := make(chan error, 1)
	go func() {
		serveErrCh <- httpSrv.Serve(ln)
	}()

	var serveErr error
	select {
	case <-ctx.Done():
		fmt.Fprintf(stdout, "shutting down gentle-mobile-hub...\n")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), defaultShutdownTimeout)
		defer cancel()

		httpErr := httpSrv.Shutdown(shutdownCtx)
		if err := <-serveErrCh; err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErr = errors.Join(serveErr, err)
		}
		if httpErr != nil && !errors.Is(httpErr, http.ErrServerClosed) {
			serveErr = errors.Join(serveErr, httpErr)
		}
		if err := reg.Close(shutdownCtx); err != nil {
			serveErr = errors.Join(serveErr, err)
		}
		if err := store.Close(); err != nil {
			serveErr = errors.Join(serveErr, err)
		}
	case err := <-serveErrCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErr = err
		}
		cleanupCtx, cancel := context.WithTimeout(context.Background(), defaultShutdownTimeout)
		defer cancel()
		if closeErr := reg.Close(cleanupCtx); closeErr != nil {
			serveErr = errors.Join(serveErr, closeErr)
		}
		if closeErr := store.Close(); closeErr != nil {
			serveErr = errors.Join(serveErr, closeErr)
		}
	}

	if serveErr != nil {
		fmt.Fprintf(stderr, "error: server shutdown: %v\n", serveErr)
		return 1
	}
	return 0
}

func overlayLookup(env func(string) string, overrides map[string]string) func(string) (string, bool) {
	return func(key string) (string, bool) {
		if v, ok := overrides[key]; ok {
			return v, true
		}
		if env == nil {
			return "", false
		}
		v := env(key)
		if v == "" {
			return "", false
		}
		return v, true
	}
}

func doctorConfigLookup(env func(string) string, overrides map[string]string) func(string) (string, bool) {
	base := overlayLookup(env, overrides)
	return func(key string) (string, bool) {
		switch key {
		case "GENTLE_MOBILE_ANDROID_HOME", "GENTLE_MOBILE_PUBLIC_HOST", "GENTLE_MOBILE_HUB_PORT":
			return base(key)
		default:
			return "", false
		}
	}
}

func extractBindHost(addr string) string {
	host, _, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		return "127.0.0.1"
	}
	if host == "" {
		return "0.0.0.0"
	}
	return host
}
