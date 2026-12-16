package provider_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/JunDavd/gentle-mobile-hub/internal/domain"
	"github.com/JunDavd/gentle-mobile-hub/internal/provider"
)

type stubUnavailableProvider struct {
	plat domain.Platform
	devs []domain.Device
	err  error
}

func (s stubUnavailableProvider) Platform() domain.Platform { return s.plat }
func (s stubUnavailableProvider) List(context.Context) ([]domain.Device, error) {
	return s.devs, s.err
}
func (s stubUnavailableProvider) Boot(context.Context, string) (domain.Device, error) {
	return domain.Device{}, nil
}
func (s stubUnavailableProvider) Install(context.Context, string, string) error { return nil }
func (s stubUnavailableProvider) Shutdown(context.Context, string) error        { return nil }
func (s stubUnavailableProvider) Doctor(context.Context) []domain.DoctorCheck   { return nil }

func TestRegistryListSkipsUnavailablePlatformWhenOtherPlatformSucceeds(t *testing.T) {
	androidMissing := stubUnavailableProvider{
		plat: domain.PlatformAndroid,
		err:  fmt.Errorf("%w: adb", domain.ErrToolUnavailable),
	}
	iosReady := stubUnavailableProvider{
		plat: domain.PlatformIOS,
		devs: []domain.Device{{
			ID:       "SIM-1",
			Name:     "iPhone 16",
			Platform: domain.PlatformIOS,
			State:    domain.StateShutdown,
		}},
	}
	reg := provider.NewRegistry(provider.RegistryOptions{DisableBackgroundReaper: true}, androidMissing, iosReady)
	devs, err := reg.List(context.Background(), "")
	if err != nil {
		t.Fatalf("Registry.List(\"\") failed on iOS-only host (no adb): %v", err)
	}
	if len(devs) != 1 || devs[0].ID != "SIM-1" {
		t.Fatalf("got devices %+v, want [SIM-1]", devs)
	}
}

func TestRegistryListReturnsErrorWhenAllPlatformsUnavailable(t *testing.T) {
	androidMissing := stubUnavailableProvider{
		plat: domain.PlatformAndroid,
		err:  fmt.Errorf("%w: adb", domain.ErrToolUnavailable),
	}
	iosUnsupported := stubUnavailableProvider{
		plat: domain.PlatformIOS,
		err:  domain.ErrUnsupportedPlatform,
	}
	reg := provider.NewRegistry(provider.RegistryOptions{DisableBackgroundReaper: true}, androidMissing, iosUnsupported)
	_, err := reg.List(context.Background(), "")
	if !errors.Is(err, domain.ErrToolUnavailable) {
		t.Fatalf("Registry.List(\"\") error = %v, want ErrToolUnavailable", err)
	}
}
