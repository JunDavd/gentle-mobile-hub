package npmcli

import (
	"reflect"
	"testing"
)

func TestDirectCommands(t *testing.T) {
	for _, tt := range []struct {
		name    string
		windows bool
		path    string
	}{
		{"Unix", false, "/usr/local/bin/agent-device"},
		{"Unix custom command", false, "/opt/agent-device.cmd"},
		{"Windows native", true, `C:\Program Files\expo-device-hub.exe`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := Resolver{Windows: tt.windows}
			cmd, err := r.Resolve(tt.path, "agent-device", func(name string) (string, error) { return name, nil })
			args := []string{"fill", "a & b"}
			if err != nil || cmd.Path != tt.path || !reflect.DeepEqual(cmd.Args(args), args) {
				t.Fatalf("direct command = %+v, err = %v", cmd, err)
			}
		})
	}
}
