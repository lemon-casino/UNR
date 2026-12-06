package host

import "testing"

func TestIsWindowRectVisibleOnMonitors(t *testing.T) {
	primary := WindowRect{0, 0, 1920, 1040}
	secondary := WindowRect{1920, 0, 3840, 1040}
	leftMonitor := WindowRect{-1920, 40, 0, 1080}

	for _, tt := range []struct {
		name      string
		rect      WindowRect
		workAreas []WindowRect
		want      bool
	}{
		{"centered on primary", WindowRect{200, 100, 1480, 820}, []WindowRect{primary}, true},
		{"borderless fullscreen covers work area", WindowRect{0, 0, 1920, 1080}, []WindowRect{primary}, true},
		{"on secondary monitor", WindowRect{2000, 100, 3280, 820}, []WindowRect{primary, secondary}, true},
		{"on negative-x monitor", WindowRect{-1600, 100, -320, 820}, []WindowRect{leftMonitor, primary}, true},
		{"partially on screen above threshold", WindowRect{1840, 100, 3120, 820}, []WindowRect{primary}, true},
		{"barely touching right edge below threshold", WindowRect{1900, 100, 3180, 820}, []WindowRect{primary}, false},
		{"completely off-screen right (disconnected secondary)", WindowRect{2000, 100, 3280, 820}, []WindowRect{primary}, false},
		{"completely off-screen negative coordinates", WindowRect{-3200, -2400, -1920, -1680}, []WindowRect{primary}, false},
		{"below taskbar off-screen", WindowRect{100, 1040, 1380, 1760}, []WindowRect{primary}, false},
		{"zero-size window", WindowRect{100, 100, 100, 100}, []WindowRect{primary}, false},
		{"empty monitor list", WindowRect{100, 100, 1380, 820}, nil, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := isWindowRectVisibleOnMonitors(tt.rect, tt.workAreas); got != tt.want {
				t.Errorf("isWindowRectVisibleOnMonitors(%+v, %+v) = %v, want %v", tt.rect, tt.workAreas, got, tt.want)
			}
		})
	}
}

func TestRescueOffscreenWindowRect(t *testing.T) {
	work := WindowRect{0, 0, 1920, 1040}
	for _, tt := range []struct {
		name string
		win  WindowRect
		want WindowRect
	}{
		{"preserves normal off-screen size", WindowRect{2500, 100, 3780, 820}, WindowRect{320, 160, 1600, 880}},
		{"clamps oversized window to work area", WindowRect{-4000, -2000, -1000, 0}, work},
		{"falls back on zero-size rect", WindowRect{-32000, -32000, -32000, -32000}, computeFallbackWindowRect(work)},
		{"falls back on tiny rect", WindowRect{5000, 5000, 5050, 5040}, computeFallbackWindowRect(work)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := rescueOffscreenWindowRect(tt.win, work); got != tt.want {
				t.Errorf("rescueOffscreenWindowRect(%+v, %+v) = %+v, want %+v", tt.win, work, got, tt.want)
			}
		})
	}
}
