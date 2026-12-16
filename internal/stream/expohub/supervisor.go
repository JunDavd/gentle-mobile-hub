package expohub

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/JunDavd/gentle-mobile-hub/internal/domain"
	"github.com/JunDavd/gentle-mobile-hub/internal/npmcli"
)

const (
	defaultBinary       = "expo-device-hub"
	defaultBindHost     = "127.0.0.1"
	defaultPort         = 3400
	defaultReadyTimeout = 15 * time.Second
	defaultPollInterval = 100 * time.Millisecond
)

var tokenPattern = regexp.MustCompile(`[?&]token=([A-Za-z0-9._~-]+)`)

// Process represents a long-running supervised child process.
type Process interface {
	Stdout() io.ReadCloser
	Stderr() io.ReadCloser
	Wait() error
	Kill() error
}

// ProcessStarter spawns a supervised process without shell interpolation.
type ProcessStarter func(ctx context.Context, name string, args ...string) (Process, error)

// Options configures the expo-device-hub StreamHub supervisor.
type Options struct {
	BindHost     string
	PublicHost   string
	Port         int
	Binary       string
	Runner       domain.CommandRunner
	Starter      ProcessStarter
	HTTPClient   *http.Client
	ReadyTimeout time.Duration
	PollInterval time.Duration
}

// Supervisor manages an authenticated `expo-device-hub` streaming process.
type Supervisor struct {
	bindHost     string
	publicHost   string
	port         int
	binary       string
	resolver     npmcli.Resolver
	runner       domain.CommandRunner
	starter      ProcessStarter
	httpClient   *http.Client
	readyTimeout time.Duration
	pollInterval time.Duration

	opMu sync.Mutex

	stateMu sync.Mutex
	proc    Process
	token   string
	exitCh  chan error
	running bool
}

var _ domain.StreamHub = (*Supervisor)(nil)

// New constructs an expo-device-hub Supervisor with safe defaults.
func New(opts Options) *Supervisor {
	bindHost := strings.TrimSpace(opts.BindHost)
	if bindHost == "" {
		bindHost = defaultBindHost
	}
	port := opts.Port
	if port <= 0 {
		port = defaultPort
	}
	bin := strings.TrimSpace(opts.Binary)
	if bin == "" {
		bin = defaultBinary
	}
	starter := opts.Starter
	if starter == nil {
		starter = defaultProcessStarter
	}
	httpClient := opts.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 2 * time.Second}
	}
	readyTimeout := opts.ReadyTimeout
	if readyTimeout <= 0 {
		readyTimeout = defaultReadyTimeout
	}
	pollInterval := opts.PollInterval
	if pollInterval <= 0 {
		pollInterval = defaultPollInterval
	}

	return &Supervisor{
		bindHost:     bindHost,
		publicHost:   strings.TrimSpace(opts.PublicHost),
		port:         port,
		binary:       bin,
		resolver:     npmcli.Host(),
		runner:       opts.Runner,
		starter:      starter,
		httpClient:   httpClient,
		readyTimeout: readyTimeout,
		pollInterval: pollInterval,
	}
}

// EnsureRunning starts `expo-device-hub --host <bind> --port <port> --require-token`
// if not already running, waits for the session token and `/readyz` HTTP 200,
// and returns the public base URL and minted token.
func (s *Supervisor) EnsureRunning(ctx context.Context) (string, string, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()

	s.stateMu.Lock()
	if s.running && s.proc != nil && s.token != "" {
		tok := s.token
		s.stateMu.Unlock()
		return s.publicBaseURL(), tok, nil
	}
	s.stateMu.Unlock()

	cmd, err := s.resolver.Resolve(s.binary, defaultBinary, s.lookPath)
	if err != nil {
		return "", "", err
	}

	args := []string{
		"--host", s.bindHost,
		"--port", strconv.Itoa(s.port),
		"--require-token",
	}
	proc, err := s.starter(ctx, cmd.Path, cmd.Args(args)...)
	if err != nil {
		return "", "", fmt.Errorf("start expo-device-hub: %w", err)
	}

	tokenCh := make(chan string, 1)
	if stdout := proc.Stdout(); stdout != nil {
		go scanForToken(stdout, tokenCh)
	}
	if stderr := proc.Stderr(); stderr != nil {
		go scanForToken(stderr, tokenCh)
	}

	exitCh := make(chan error, 1)
	var procExited bool
	go func() {
		waitErr := proc.Wait()
		s.stateMu.Lock()
		procExited = true
		if s.proc == proc {
			s.running = false
			s.proc = nil
			s.token = ""
			s.exitCh = nil
		}
		s.stateMu.Unlock()
		exitCh <- waitErr
		close(exitCh)
	}()

	readyCtx, cancel := context.WithTimeout(ctx, s.readyTimeout)
	defer cancel()

	token, err := s.waitUntilReady(readyCtx, tokenCh, exitCh)
	if err != nil {
		_ = proc.Kill()
		select {
		case <-exitCh:
		case <-time.After(2 * time.Second):
		}
		return "", "", err
	}

	s.stateMu.Lock()
	if procExited {
		s.stateMu.Unlock()
		return "", "", fmt.Errorf("expo-device-hub exited right after becoming ready")
	}
	s.proc = proc
	s.token = token
	s.exitCh = exitCh
	s.running = true
	s.stateMu.Unlock()

	return s.publicBaseURL(), token, nil
}

// PreviewURL ensures the streaming hub is running and returns the authenticated
// browser URL for viewing the device.
func (s *Supervisor) PreviewURL(ctx context.Context, _ domain.Device) (string, error) {
	_, token, err := s.EnsureRunning(ctx)
	if err != nil {
		return "", err
	}

	u := &url.URL{
		Scheme: "http",
		Host:   net.JoinHostPort(s.effectivePublicHost(), strconv.Itoa(s.port)),
		Path:   "/",
	}
	q := url.Values{}
	q.Set("token", token)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// Stop terminates the supervised `expo-device-hub` process cleanly.
func (s *Supervisor) Stop(ctx context.Context) error {
	s.opMu.Lock()
	defer s.opMu.Unlock()

	s.stateMu.Lock()
	proc := s.proc
	exitCh := s.exitCh
	running := s.running
	s.stateMu.Unlock()

	if !running || proc == nil {
		return nil
	}

	killErr := proc.Kill()
	if exitCh != nil {
		select {
		case <-exitCh:
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	s.stateMu.Lock()
	if s.proc == proc {
		s.proc = nil
		s.token = ""
		s.exitCh = nil
		s.running = false
	}
	s.stateMu.Unlock()

	return killErr
}

// Doctor checks whether `expo-device-hub` is available on PATH.
func (s *Supervisor) Doctor(_ context.Context) domain.DoctorCheck {
	cmd, err := s.resolver.Resolve(s.binary, defaultBinary, s.lookPath)
	if err != nil {
		detail := "expo-device-hub not found on PATH; install with: npm install -g expo-device-hub"
		if s.resolver.Windows {
			detail = fmt.Sprintf("%v; install with: npm install -g expo-device-hub", err)
		}
		return domain.DoctorCheck{
			Name:     "expo-device-hub",
			OK:       false,
			Detail:   detail,
			Required: true,
		}
	}
	return domain.DoctorCheck{
		Name:     "expo-device-hub",
		OK:       true,
		Detail:   cmd.Path,
		Required: true,
	}
}

func (s *Supervisor) waitUntilReady(ctx context.Context, tokenCh <-chan string, exitCh <-chan error) (string, error) {
	var token string
	var ready bool

	ticker := time.NewTicker(s.pollInterval)
	defer ticker.Stop()

	trimmed := strings.Trim(s.bindHost, "[]")
	readyHost := trimmed
	switch trimmed {
	case "", "0.0.0.0":
		readyHost = "127.0.0.1"
	case "::":
		readyHost = "::1"
	}
	readyURL := (&url.URL{
		Scheme: "http",
		Host:   net.JoinHostPort(readyHost, strconv.Itoa(s.port)),
		Path:   "/readyz",
	}).String()

	checkReady := func() bool {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, readyURL, nil)
		if err != nil {
			return false
		}
		resp, err := s.httpClient.Do(req)
		if err != nil {
			return false
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	}

	for {
		if !ready && checkReady() {
			ready = true
		}
		if ready && token != "" {
			return token, nil
		}

		select {
		case tok := <-tokenCh:
			if tok != "" {
				token = tok
			}
			if ready && token != "" {
				return token, nil
			}
		case exitErr := <-exitCh:
			if exitErr != nil {
				return "", fmt.Errorf("expo-device-hub exited before becoming ready: %w", exitErr)
			}
			return "", fmt.Errorf("expo-device-hub exited unexpectedly before becoming ready")
		case <-ctx.Done():
			return "", fmt.Errorf("timed out waiting for expo-device-hub readiness (tokenFound=%v, readyz=%v): %w", token != "", ready, ctx.Err())
		case <-ticker.C:
		}
	}
}

func (s *Supervisor) publicBaseURL() string {
	u := &url.URL{
		Scheme: "http",
		Host:   net.JoinHostPort(s.effectivePublicHost(), strconv.Itoa(s.port)),
	}
	return u.String()
}

func (s *Supervisor) effectivePublicHost() string {
	if s.publicHost != "" {
		return strings.Trim(s.publicHost, "[]")
	}
	host := strings.Trim(s.bindHost, "[]")
	switch host {
	case "", "0.0.0.0", "::":
		return "127.0.0.1"
	default:
		return host
	}
}

func (s *Supervisor) lookPath(name string) (string, error) {
	if s.runner != nil {
		return s.runner.LookPath(name)
	}
	path, err := exec.LookPath(name)
	if err != nil {
		return "", fmt.Errorf("%w: %s: %w", domain.ErrToolUnavailable, name, err)
	}
	return path, nil
}

func scanForToken(r io.ReadCloser, tokenCh chan<- string) {
	defer r.Close()
	scanner := bufio.NewScanner(r)
	buf := make([]byte, 0, 64*1024)
	scanner.Buffer(buf, 1024*1024)
	sent := false
	for scanner.Scan() {
		if !sent {
			if m := tokenPattern.FindStringSubmatch(scanner.Text()); len(m) == 2 && m[1] != "" {
				select {
				case tokenCh <- m[1]:
					sent = true
				default:
					sent = true
				}
			}
		}
	}
}

type osProcess struct {
	cmd    *exec.Cmd
	stdout io.ReadCloser
	stderr io.ReadCloser
}

func (p *osProcess) Stdout() io.ReadCloser { return p.stdout }
func (p *osProcess) Stderr() io.ReadCloser { return p.stderr }
func (p *osProcess) Wait() error           { return p.cmd.Wait() }
func (p *osProcess) Kill() error {
	if p.cmd.Process == nil {
		return nil
	}
	return p.cmd.Process.Kill()
}

func defaultProcessStarter(_ context.Context, name string, args ...string) (Process, error) {
	cmd := exec.Command(name, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdout.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = stdout.Close()
		_ = stderr.Close()
		return nil, err
	}
	return &osProcess{
		cmd:    cmd,
		stdout: stdout,
		stderr: stderr,
	}, nil
}
