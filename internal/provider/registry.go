package provider

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/JunDavd/gentle-mobile-hub/internal/domain"
)

const defaultReapInterval = time.Minute

// RegistryOptions configures a multi-platform DeviceManager Registry.
type RegistryOptions struct {
	IdleTTL                 time.Duration
	ReapInterval            time.Duration
	StreamHub               domain.StreamHub
	Now                     func() time.Time
	DisableBackgroundReaper bool
	// ReapTicks allows tests to inject deterministic reaper ticks.
	ReapTicks <-chan time.Time
}

type trackedDevice struct {
	platform     domain.Platform
	lastActivity time.Time
}

// Registry routes device lifecycle calls to platform providers, integrates
// streaming preview URLs on boot, and reaps idle booted devices.
type Registry struct {
	providers map[domain.Platform]domain.DeviceProvider
	platforms []domain.Platform
	streamHub domain.StreamHub
	idleTTL   time.Duration
	now       func() time.Time

	mu      sync.Mutex
	tracked map[string]trackedDevice

	reaperCancel context.CancelFunc
	reaperWG     sync.WaitGroup
	closeOnce    sync.Once
	closeErr     error
}

var _ domain.DeviceManager = (*Registry)(nil)

// NewRegistry creates a Registry over the supplied platform DeviceProviders.
func NewRegistry(opts RegistryOptions, providers ...domain.DeviceProvider) *Registry {
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	byPlatform := make(map[domain.Platform]domain.DeviceProvider, len(providers))
	platforms := make([]domain.Platform, 0, len(providers))
	for _, p := range providers {
		if p == nil {
			continue
		}
		plat := p.Platform()
		if _, exists := byPlatform[plat]; !exists {
			platforms = append(platforms, plat)
		}
		byPlatform[plat] = p
	}
	sort.Slice(platforms, func(i, j int) bool {
		return platforms[i] < platforms[j]
	})

	r := &Registry{
		providers: byPlatform,
		platforms: platforms,
		streamHub: opts.StreamHub,
		idleTTL:   opts.IdleTTL,
		now:       nowFn,
		tracked:   make(map[string]trackedDevice),
	}

	if !opts.DisableBackgroundReaper && opts.IdleTTL > 0 {
		ctx, cancel := context.WithCancel(context.Background())
		r.reaperCancel = cancel

		interval := opts.ReapInterval
		if interval <= 0 {
			interval = opts.IdleTTL / 2
			if interval > defaultReapInterval {
				interval = defaultReapInterval
			}
			if interval < time.Second {
				interval = time.Second
			}
		}

		r.reaperWG.Add(1)
		go r.runReaper(ctx, interval, opts.ReapTicks)
	}

	return r
}

// List returns devices for the requested platform, or across all registered
// platforms when platform is empty.
func (r *Registry) List(ctx context.Context, platform domain.Platform) ([]domain.Device, error) {
	if platform != "" {
		p, err := r.providerFor(platform)
		if err != nil {
			return nil, err
		}
		return p.List(ctx)
	}

	var all []domain.Device
	var firstUnavailableErr error
	succeeded := false
	for _, plat := range r.platforms {
		p := r.providers[plat]
		devs, err := p.List(ctx)
		if err != nil {
			if errors.Is(err, domain.ErrUnsupportedPlatform) || errors.Is(err, domain.ErrToolUnavailable) {
				if firstUnavailableErr == nil {
					firstUnavailableErr = err
				}
				continue
			}
			return nil, err
		}
		succeeded = true
		all = append(all, devs...)
	}
	if !succeeded && firstUnavailableErr != nil {
		return nil, firstUnavailableErr
	}
	return all, nil
}

// Boot starts a device via its platform provider, records activity for idle
// reaping, and populates streaming preview metadata when StreamHub is configured.
func (r *Registry) Boot(ctx context.Context, platform domain.Platform, idOrName string) (domain.BootResult, error) {
	p, err := r.providerFor(platform)
	if err != nil {
		return domain.BootResult{}, err
	}

	dev, err := p.Boot(ctx, idOrName)
	if err != nil {
		return domain.BootResult{}, err
	}

	r.track(platform, dev.ID)

	res := domain.BootResult{
		Device: dev,
	}

	if r.streamHub != nil {
		baseURL, _, err := r.streamHub.EnsureRunning(ctx)
		if err != nil {
			return domain.BootResult{}, fmt.Errorf("ensure stream hub running: %w", err)
		}
		previewURL, err := r.streamHub.PreviewURL(ctx, dev)
		if err != nil {
			return domain.BootResult{}, fmt.Errorf("resolve stream preview URL: %w", err)
		}
		res.PreviewURL = previewURL
		res.StreamPort = extractPort(previewURL)
		if res.StreamPort == 0 {
			res.StreamPort = extractPort(baseURL)
		}
	}

	return res, nil
}

// Install delegates artifact installation to the platform provider and updates activity.
func (r *Registry) Install(ctx context.Context, platform domain.Platform, deviceID, artifactPath string) error {
	p, err := r.providerFor(platform)
	if err != nil {
		return err
	}
	if err := p.Install(ctx, deviceID, artifactPath); err != nil {
		return err
	}
	r.Touch(deviceID)
	return nil
}

// Shutdown stops the target device and removes it from idle tracking.
func (r *Registry) Shutdown(ctx context.Context, platform domain.Platform, deviceID string) error {
	p, err := r.providerFor(platform)
	if err != nil {
		return err
	}
	if err := p.Shutdown(ctx, deviceID); err != nil {
		return err
	}
	r.untrack(deviceID)
	return nil
}

// Touch refreshes the last-activity timestamp for deviceID so it is not reaped.
func (r *Registry) Touch(deviceID string) {
	if deviceID == "" {
		return
	}
	now := r.now()
	r.mu.Lock()
	defer r.mu.Unlock()
	if entry, ok := r.tracked[deviceID]; ok {
		entry.lastActivity = now
		r.tracked[deviceID] = entry
	}
}

// ReapIdle shuts down all tracked devices whose idle duration has reached IdleTTL.
func (r *Registry) ReapIdle(ctx context.Context) error {
	if r.idleTTL <= 0 {
		return nil
	}

	now := r.now()

	type candidate struct {
		id           string
		platform     domain.Platform
		lastActivity time.Time
	}

	r.mu.Lock()
	var expired []candidate
	for id, entry := range r.tracked {
		if now.Sub(entry.lastActivity) >= r.idleTTL {
			expired = append(expired, candidate{
				id:           id,
				platform:     entry.platform,
				lastActivity: entry.lastActivity,
			})
		}
	}
	r.mu.Unlock()

	sort.Slice(expired, func(i, j int) bool {
		return expired[i].id < expired[j].id
	})

	var errs []error
	for _, cand := range expired {
		p, err := r.providerFor(cand.platform)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if err := p.Shutdown(ctx, cand.id); err != nil {
			errs = append(errs, fmt.Errorf("reap idle device %q (%s): %w", cand.id, cand.platform, err))
			continue
		}

		r.mu.Lock()
		if cur, ok := r.tracked[cand.id]; ok && cur.lastActivity.Equal(cand.lastActivity) {
			delete(r.tracked, cand.id)
		}
		r.mu.Unlock()
	}

	return errors.Join(errs...)
}

// Doctor collects diagnostic checks from all registered providers and StreamHub.
func (r *Registry) Doctor(ctx context.Context) []domain.DoctorCheck {
	var checks []domain.DoctorCheck
	for _, plat := range r.platforms {
		p := r.providers[plat]
		checks = append(checks, p.Doctor(ctx)...)
	}
	if r.streamHub != nil {
		checks = append(checks, r.streamHub.Doctor(ctx))
	}
	return checks
}

// Close stops the background idle reaper and shuts down the supervised StreamHub.
func (r *Registry) Close(ctx context.Context) error {
	r.closeOnce.Do(func() {
		if r.reaperCancel != nil {
			r.reaperCancel()
			done := make(chan struct{})
			go func() {
				r.reaperWG.Wait()
				close(done)
			}()
			select {
			case <-done:
			case <-ctx.Done():
				r.closeErr = errors.Join(r.closeErr, ctx.Err())
			}
		}

		if r.streamHub != nil {
			if err := r.streamHub.Stop(ctx); err != nil {
				r.closeErr = errors.Join(r.closeErr, err)
			}
		}
	})
	return r.closeErr
}

func (r *Registry) runReaper(ctx context.Context, interval time.Duration, externalTicks <-chan time.Time) {
	defer r.reaperWG.Done()

	var ticker *time.Ticker
	ticks := externalTicks
	if ticks == nil {
		ticker = time.NewTicker(interval)
		defer ticker.Stop()
		ticks = ticker.C
	}

	for {
		select {
		case <-ctx.Done():
			return
		case _, ok := <-ticks:
			if !ok {
				return
			}
			_ = r.ReapIdle(ctx)
		}
	}
}

func (r *Registry) providerFor(platform domain.Platform) (domain.DeviceProvider, error) {
	if !platform.Valid() {
		return nil, fmt.Errorf("%w: %q", domain.ErrUnsupportedPlatform, platform)
	}
	p, ok := r.providers[platform]
	if !ok {
		return nil, fmt.Errorf("%w: no provider registered for %q", domain.ErrUnsupportedPlatform, platform)
	}
	return p, nil
}

func (r *Registry) track(platform domain.Platform, deviceID string) {
	if deviceID == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tracked[deviceID] = trackedDevice{
		platform:     platform,
		lastActivity: r.now(),
	}
}

func (r *Registry) untrack(deviceID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.tracked, deviceID)
}

func extractPort(rawURL string) int {
	u, err := url.Parse(rawURL)
	if err != nil {
		return 0
	}
	portStr := u.Port()
	if portStr == "" {
		return 0
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 {
		return 0
	}
	return port
}
