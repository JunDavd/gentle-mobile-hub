package provider

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/JunDavd/gentle-mobile-hub/internal/domain"
)

type fakeProvider struct {
	mu           sync.Mutex
	platform     domain.Platform
	devices      []domain.Device
	listErr      error
	bootDevice   domain.Device
	bootErr      error
	installed    []string
	shutdownIDs  []string
	shutdownErr  error
	doctorChecks []domain.DoctorCheck
}

func (p *fakeProvider) Platform() domain.Platform { return p.platform }

func (p *fakeProvider) List(_ context.Context) ([]domain.Device, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.listErr != nil {
		return nil, p.listErr
	}
	return append([]domain.Device(nil), p.devices...), nil
}

func (p *fakeProvider) Boot(_ context.Context, idOrName string) (domain.Device, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.bootErr != nil {
		return domain.Device{}, p.bootErr
	}
	dev := p.bootDevice
	if dev.ID == "" {
		dev = domain.Device{
			ID:       idOrName,
			Name:     idOrName,
			Platform: p.platform,
			State:    domain.StateBooted,
		}
	}
	return dev, nil
}

func (p *fakeProvider) Install(_ context.Context, deviceID, artifactPath string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.installed = append(p.installed, deviceID+":"+artifactPath)
	return nil
}

func (p *fakeProvider) Shutdown(_ context.Context, deviceID string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.shutdownErr != nil {
		return p.shutdownErr
	}
	p.shutdownIDs = append(p.shutdownIDs, deviceID)
	return nil
}

func (p *fakeProvider) Doctor(_ context.Context) []domain.DoctorCheck {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]domain.DoctorCheck(nil), p.doctorChecks...)
}

func (p *fakeProvider) getShutdownIDs() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.shutdownIDs...)
}

type fakeStreamHub struct {
	mu           sync.Mutex
	baseURL      string
	token        string
	previewURL   string
	ensureErr    error
	previewErr   error
	stopCalled   bool
	ensureCalled int
	doctorCheck  domain.DoctorCheck
}

func (h *fakeStreamHub) EnsureRunning(_ context.Context) (string, string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.ensureCalled++
	if h.ensureErr != nil {
		return "", "", h.ensureErr
	}
	return h.baseURL, h.token, nil
}

func (h *fakeStreamHub) PreviewURL(_ context.Context, _ domain.Device) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.previewErr != nil {
		return "", h.previewErr
	}
	return h.previewURL, nil
}

func (h *fakeStreamHub) Stop(_ context.Context) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.stopCalled = true
	return nil
}

func (h *fakeStreamHub) Doctor(_ context.Context) domain.DoctorCheck {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.doctorCheck
}

func TestRegistryRoutingAndStreamIntegration(t *testing.T) {
	androidP := &fakeProvider{
		platform: domain.PlatformAndroid,
		devices: []domain.Device{
			{ID: "emulator-5554", Name: "Pixel_8", Platform: domain.PlatformAndroid, State: domain.StateBooted},
		},
		bootDevice: domain.Device{ID: "emulator-5554", Name: "Pixel_8", Platform: domain.PlatformAndroid, State: domain.StateBooted},
		doctorChecks: []domain.DoctorCheck{
			{Name: "adb", OK: true, Required: true},
		},
	}
	iosP := &fakeProvider{
		platform: domain.PlatformIOS,
		listErr:  domain.ErrUnsupportedPlatform,
		doctorChecks: []domain.DoctorCheck{
			{Name: "ios-simctl", OK: false, Required: false},
		},
	}
	hub := &fakeStreamHub{
		baseURL:     "http://127.0.0.1:3400",
		token:       "secret-tok",
		previewURL:  "http://mac.tail.ts.net:3400/?token=secret-tok",
		doctorCheck: domain.DoctorCheck{Name: "expo-device-hub", OK: true, Required: true},
	}

	reg := NewRegistry(RegistryOptions{
		IdleTTL:                 30 * time.Minute,
		StreamHub:               hub,
		DisableBackgroundReaper: true,
	}, androidP, iosP)
	defer func() {
		if err := reg.Close(context.Background()); err != nil {
			t.Fatalf("Close() error = %v", err)
		}
	}()

	// All-platforms list skips ErrUnsupportedPlatform from iOS on non-macOS.
	all, err := reg.List(context.Background(), "")
	if err != nil {
		t.Fatalf("List(all) error = %v", err)
	}
	if len(all) != 1 || all[0].ID != "emulator-5554" {
		t.Fatalf("List(all) = %+v, want 1 android device", all)
	}

	// Explicit unsupported platform returns ErrUnsupportedPlatform.
	if _, err := reg.List(context.Background(), domain.PlatformIOS); !errors.Is(err, domain.ErrUnsupportedPlatform) {
		t.Fatalf("List(ios) error = %v, want ErrUnsupportedPlatform", err)
	}

	// Boot populates PreviewURL and StreamPort.
	res, err := reg.Boot(context.Background(), domain.PlatformAndroid, "Pixel_8")
	if err != nil {
		t.Fatalf("Boot() error = %v", err)
	}
	if res.PreviewURL != "http://mac.tail.ts.net:3400/?token=secret-tok" {
		t.Fatalf("PreviewURL = %q", res.PreviewURL)
	}
	if res.StreamPort != 3400 {
		t.Fatalf("StreamPort = %d, want 3400", res.StreamPort)
	}

	// Doctor aggregates providers and stream hub.
	checks := reg.Doctor(context.Background())
	if len(checks) != 3 {
		t.Fatalf("len(Doctor()) = %d, want 3: %+v", len(checks), checks)
	}
}

func TestRegistryBootDegradesGracefullyWithoutStreamHub(t *testing.T) {
	androidP := &fakeProvider{
		platform:   domain.PlatformAndroid,
		bootDevice: domain.Device{ID: "emulator-5554", Name: "Pixel_8", Platform: domain.PlatformAndroid, State: domain.StateBooted},
	}

	reg := NewRegistry(RegistryOptions{
		DisableBackgroundReaper: true,
	}, androidP)
	defer func() { _ = reg.Close(context.Background()) }()

	res, err := reg.Boot(context.Background(), domain.PlatformAndroid, "Pixel_8")
	if err != nil {
		t.Fatalf("Boot() error = %v", err)
	}
	if res.PreviewURL != "" || res.StreamPort != 0 {
		t.Fatalf("expected empty preview info when StreamHub is nil, got %+v", res)
	}
}

func TestRegistryIdleTTLReaperAndTouch(t *testing.T) {
	var clockMu sync.Mutex
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	getNow := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		defer clockMu.Unlock()
		now = now.Add(d)
	}

	androidP := &fakeProvider{platform: domain.PlatformAndroid}
	reg := NewRegistry(RegistryOptions{
		IdleTTL:                 10 * time.Minute,
		Now:                     getNow,
		DisableBackgroundReaper: true,
	}, androidP)
	defer func() { _ = reg.Close(context.Background()) }()

	if _, err := reg.Boot(context.Background(), domain.PlatformAndroid, "emu-1"); err != nil {
		t.Fatalf("Boot(emu-1) error = %v", err)
	}
	if _, err := reg.Boot(context.Background(), domain.PlatformAndroid, "emu-2"); err != nil {
		t.Fatalf("Boot(emu-2) error = %v", err)
	}

	// Advance 6m and touch emu-1; neither should be reaped yet.
	advance(6 * time.Minute)
	reg.Touch("emu-1")
	if err := reg.ReapIdle(context.Background()); err != nil {
		t.Fatalf("ReapIdle() error = %v", err)
	}
	if got := androidP.getShutdownIDs(); len(got) != 0 {
		t.Fatalf("unexpected early shutdowns: %v", got)
	}

	// Advance another 5m (emu-2 is 11m idle -> reaped; emu-1 is 5m idle -> stays alive).
	advance(5 * time.Minute)
	if err := reg.ReapIdle(context.Background()); err != nil {
		t.Fatalf("ReapIdle() error = %v", err)
	}
	got := androidP.getShutdownIDs()
	if len(got) != 1 || got[0] != "emu-2" {
		t.Fatalf("shutdownIDs = %v, want [emu-2]", got)
	}

	// Advance another 6m (emu-1 is now 11m idle -> reaped).
	advance(6 * time.Minute)
	if err := reg.ReapIdle(context.Background()); err != nil {
		t.Fatalf("ReapIdle() error = %v", err)
	}
	got = androidP.getShutdownIDs()
	if len(got) != 2 || got[1] != "emu-1" {
		t.Fatalf("shutdownIDs = %v, want [emu-2 emu-1]", got)
	}

	// Manually shut down device should not be reaped again later.
	if _, err := reg.Boot(context.Background(), domain.PlatformAndroid, "emu-3"); err != nil {
		t.Fatalf("Boot(emu-3) error = %v", err)
	}
	if err := reg.Shutdown(context.Background(), domain.PlatformAndroid, "emu-3"); err != nil {
		t.Fatalf("Shutdown(emu-3) error = %v", err)
	}
	advance(20 * time.Minute)
	if err := reg.ReapIdle(context.Background()); err != nil {
		t.Fatalf("ReapIdle() after manual shutdown error = %v", err)
	}
	got = androidP.getShutdownIDs()
	if len(got) != 3 || got[2] != "emu-3" {
		t.Fatalf("shutdownIDs = %v, want exactly one shutdown for emu-3", got)
	}
}

func TestRegistryBackgroundReaperConcurrencyAndCleanClose(t *testing.T) {
	androidP := &fakeProvider{platform: domain.PlatformAndroid}
	hub := &fakeStreamHub{
		baseURL:    "http://127.0.0.1:3400",
		token:      "tok",
		previewURL: "http://127.0.0.1:3400/?token=tok",
	}

	tickCh := make(chan time.Time, 1)
	var clockMu sync.Mutex
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

	reg := NewRegistry(RegistryOptions{
		IdleTTL:   5 * time.Minute,
		StreamHub: hub,
		Now: func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()
			return now
		},
		ReapTicks: tickCh,
	}, androidP)

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			_, _ = reg.Boot(context.Background(), domain.PlatformAndroid, id)
			reg.Touch(id)
			_ = reg.Install(context.Background(), domain.PlatformAndroid, id, "/tmp/app.apk")
		}("emu-" + string(rune('a'+i)))
	}
	wg.Wait()

	// Advance clock past TTL and send a tick.
	clockMu.Lock()
	now = now.Add(10 * time.Minute)
	clockMu.Unlock()
	tickCh <- now

	// Close must stop background reaper cleanly and stop StreamHub.
	if err := reg.Close(context.Background()); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	// Second Close is idempotent.
	if err := reg.Close(context.Background()); err != nil {
		t.Fatalf("second Close() error = %v", err)
	}
	hub.mu.Lock()
	stopped := hub.stopCalled
	hub.mu.Unlock()
	if !stopped {
		t.Fatal("expected StreamHub.Stop to be called on Registry.Close")
	}
}
