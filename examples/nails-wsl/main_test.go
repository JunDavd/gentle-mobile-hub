//go:build linux

package main

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

func TestSession(t *testing.T) {
	for _, tt := range []struct {
		fail string
		want []string
	}{
		{"", []string{"check", "metro", "boot", "connect", "preview", "wait", "disconnect", "shutdown", "stop"}},
		{"check", []string{"check"}},
		{"boot", []string{"check", "metro", "boot", "stop"}},
		{"connect", []string{"check", "metro", "boot", "connect", "shutdown", "stop"}},
		{"preview", []string{"check", "metro", "boot", "connect", "preview", "disconnect", "shutdown", "stop"}},
		{"disconnect", []string{"check", "metro", "boot", "connect", "preview", "wait", "disconnect", "shutdown", "stop"}},
	} {
		t.Run("failure-"+tt.fail, func(t *testing.T) {
			var got []string
			op := func(name string) func() error {
				return func() error {
					got = append(got, name)
					if name == tt.fail {
						return errors.New(name)
					}
					return nil
				}
			}
			err := run(steps{op("check"), op("metro"), op("boot"), op("connect"), op("preview"), op("wait"), op("disconnect"), op("shutdown"), op("stop")})
			if (err != nil) != (tt.fail != "") || !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("events %v, err %v", got, err)
			}
		})
	}
}

func TestLocalControl(t *testing.T) {
	path := t.TempDir() + "/control"
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	closeServer, err := control(path, cancel)
	if err != nil {
		t.Fatal(err)
	}
	defer closeServer()
	if _, err := control(path, cancel); err == nil {
		t.Fatal("second session accepted")
	}
	if err := stopSession(path); err != nil {
		t.Fatal(err)
	}
	if ctx.Err() == nil {
		t.Fatal("no cancellation")
	}
}
