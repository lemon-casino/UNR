//go:build windows

package selfupdate

import (
	"runtime/debug"
	"testing"
)

func TestTakeoverVersionOrdering(t *testing.T) {
	build := func(stamp string) *debug.BuildInfo {
		return &debug.BuildInfo{Settings: []debug.BuildSetting{{Key: "vcs.time", Value: stamp}}}
	}
	yesterday, today := build("2026-12-03T00:00:00Z"), build("2026-12-04T00:00:00Z")
	for _, tc := range []struct {
		new, old string
		build    *debug.BuildInfo
		oldBuild *debug.BuildInfo
		want     bool
	}{
		{"v0.5.0", "v0.4.9", today, yesterday, true},
		{"v0.4.9", "v0.5.0", today, yesterday, false},
		{"v0.5.0", "v0.5.0", today, yesterday, false},
		{"v0.5.0-dev-bbbbbbb", "v0.5.0-dev-aaaaaaa", today, yesterday, true},
		{"v0.5.0-dev-aaaaaaa", "v0.5.0-dev-bbbbbbb", yesterday, today, false},
		{"v0.5.0-dev-aaaaaaa", "v0.5.0-dev-aaaaaaa", today, yesterday, false},
	} {
		if got := isNewerClient(tc.new, tc.build, tc.old, tc.oldBuild); got != tc.want {
			t.Errorf("isNewerClient(%q, %q) = %v, want %v", tc.new, tc.old, got, tc.want)
		}
	}
}
