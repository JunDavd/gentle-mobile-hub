package wslhost

import (
	"testing"
)

func TestDiscover(t *testing.T) {
	const primary = `D:\My SDK`
	const adb = "/mnt/d/My SDK/platform-tools/adb.exe"
	for _, tt := range []struct {
		name, home, root string
		windows          []string
		want             Host
	}{
		{"mapped home", "/mnt/d/My SDK/", `C:\Android`, []string{`C:\Android`}, Host{adb, primary, 8083}},
		{"linux home skipped", "/opt/android", primary, []string{`C:\Android`}, Host{adb, primary, 8083}},
		{"native candidates in order", "", "", []string{`Z:\Missing`, primary, `C:\Android`}, Host{adb, primary, 8083}},
		{"legacy last", "", "", nil, Host{"/mnt/c/Android/platform-tools/adb.exe", `C:\Android`, 8083}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("ANDROID_HOME", tt.home)
			t.Setenv("ANDROID_SDK_ROOT", tt.root)
			got, err := discover(0, func(first, last int) (snapshot, error) {
				if first != 8081 || last != 8100 {
					t.Fatalf("range %d..%d", first, last)
				}
				return snapshot{tt.windows, []int{8082, 8083}}, nil
			}, func(p string) bool { return p == adb || p == "/mnt/c/Android/platform-tools/adb.exe" }, func(p int) bool { return p != 8082 })
			if err != nil || got != tt.want {
				t.Fatalf("got %+v, %v; want %+v", got, err, tt.want)
			}
		})
	}
}

func TestPortSelection(t *testing.T) {
	t.Setenv("ANDROID_HOME", "")
	t.Setenv("ANDROID_SDK_ROOT", "")
	for _, tt := range []struct {
		name              string
		requested         int
		windows, wsl, sdk bool
		want              int
	}{
		{"low", 1023, true, true, true, 0}, {"high", 65536, true, true, true, 0}, {"negative", -1, true, true, true, 0},
		{"minimum", 1024, true, true, true, 1024}, {"maximum", 65535, true, true, true, 65535},
		{"windows busy", 9000, false, true, true, 0}, {"wsl busy", 9000, true, false, true, 0},
		{"exhausted", 0, true, false, true, 0}, {"missing adb", 9000, true, true, false, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := discover(tt.requested, func(first, last int) (snapshot, error) {
				if tt.requested != 0 && (first != tt.requested || last != first || first < 1024 || last > 65535) {
					t.Fatalf("unexpected range %d..%d", first, last)
				}
				var s snapshot
				if tt.windows {
					for p := first; p <= last; p++ {
						s.Free = append(s.Free, p)
					}
				}
				return s, nil
			}, func(string) bool { return tt.sdk }, func(int) bool { return tt.wsl })
			if got.Port != tt.want || (err != nil) != (tt.want == 0) || err != nil && got != (Host{}) {
				t.Fatalf("got %+v, %v", got, err)
			}
		})
	}
}
