//go:build linux

package host

import (
	"context"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

func probeDisplays() []DisplayInfo {
	scalePct := detectLinuxDisplayScalePct()
	if strings.TrimSpace(os.Getenv("DISPLAY")) != "" {
		if xrandr, err := exec.LookPath("xrandr"); err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
			raw, err := exec.CommandContext(ctx, xrandr, "--current").Output()
			cancel()
			if err == nil {
				if list := parseXrandrMonitors(string(raw), scalePct); len(list) > 0 {
					return list
				}
			}
		}
	}
	return probeSysfsDRMDisplays(scalePct)
}

func detectLinuxDisplayScalePct() int {
	for _, k := range []string{"GDK_SCALE", "QT_SCALE_FACTOR"} {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			if f, err := strconv.ParseFloat(v, 64); err == nil && f >= 1.0 && f <= 4.0 {
				return int(math.Round(f * 100.0))
			}
		}
	}
	if strings.TrimSpace(os.Getenv("DISPLAY")) != "" {
		if xrdb, err := exec.LookPath("xrdb"); err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 600*time.Millisecond)
			raw, err := exec.CommandContext(ctx, xrdb, "-query").Output()
			cancel()
			if err == nil {
				for _, line := range strings.Split(string(raw), "\n") {
					if strings.HasPrefix(strings.ToLower(strings.TrimSpace(line)), "xft.dpi:") {
						_, val, _ := strings.Cut(line, ":")
						if dpi, perr := strconv.ParseFloat(strings.TrimSpace(val), 64); perr == nil && dpi >= 96 && dpi <= 384 {
							return int(math.Round(dpi / 96.0 * 100.0))
						}
					}
				}
			}
		}
	}
	return 100
}

func probeSysfsDRMDisplays(scalePct int) []DisplayInfo {
	if scalePct <= 0 {
		scalePct = 100
	}
	matches, err := filepath.Glob("/sys/class/drm/card[0-9]*-*")
	if err != nil {
		return nil
	}
	sort.Strings(matches)
	var out []DisplayInfo
	for _, connDir := range matches {
		statusBytes, err := os.ReadFile(filepath.Join(connDir, "status"))
		if err != nil || strings.TrimSpace(string(statusBytes)) != "connected" {
			continue
		}
		modesBytes, err := os.ReadFile(filepath.Join(connDir, "modes"))
		if err != nil {
			continue
		}
		firstMode := ""
		for _, line := range strings.Split(string(modesBytes), "\n") {
			if s := strings.TrimSpace(line); s != "" {
				firstMode = s
				break
			}
		}
		w, h, ok := ParseResolution(firstMode)
		if !ok {
			continue
		}
		name := filepath.Base(connDir)
		if _, after, cutOK := strings.Cut(name, "-"); cutOK && after != "" {
			name = after
		}
		out = append(out, DisplayInfo{
			Name:         name,
			FriendlyName: name,
			Width:        w,
			Height:       h,
			ScalePct:     scalePct,
			Primary:      len(out) == 0,
		})
	}
	return out
}
