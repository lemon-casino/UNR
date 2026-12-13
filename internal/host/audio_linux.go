//go:build linux

package host

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// ProbeAudio inspects PipeWire, PulseAudio, and ALSA playback/capture nodes on Linux.
func ProbeAudio() AudioInfo {
	backend := detectLinuxAudioBackend()
	outDevs, inDevs := probeLinuxALSAPCM()
	outCount := len(outDevs)
	inCount := len(inDevs)
	if outCount == 0 && (backend == "pipewire" || backend == "pulseaudio") {
		outCount = 1
	}
	return AudioInfo{
		OutputCount:    outCount,
		InputCount:     inCount,
		OutputDevices:  outDevs,
		InputDevices:   inDevs,
		DefaultBackend: backend,
	}
}

func detectLinuxAudioBackend() string {
	var runtimeDirs []string
	if d := strings.TrimSpace(os.Getenv("XDG_RUNTIME_DIR")); d != "" {
		runtimeDirs = append(runtimeDirs, d)
	}
	if uid := os.Getuid(); uid >= 0 {
		runtimeDirs = append(runtimeDirs, filepath.Join("/run/user", strconv.Itoa(uid)))
	}
	for _, d := range runtimeDirs {
		if _, err := os.Stat(filepath.Join(d, "pipewire-0")); err == nil {
			return "pipewire"
		}
	}
	if strings.TrimSpace(os.Getenv("PULSE_SERVER")) != "" {
		return "pulseaudio"
	}
	for _, d := range runtimeDirs {
		if _, err := os.Stat(filepath.Join(d, "pulse", "native")); err == nil {
			return "pulseaudio"
		}
	}
	if _, err := os.Stat("/dev/snd"); err == nil {
		return "alsa"
	}
	return "none"
}

func probeLinuxALSAPCM() (outputs, inputs []string) {
	raw, err := os.ReadFile("/proc/asound/pcm")
	if err == nil {
		for _, line := range strings.Split(string(raw), "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			// Format: "00-00: ALC1220 Analog : ALC1220 Analog : playback 1 : capture 1"
			parts := strings.Split(line, ":")
			name := line
			if len(parts) >= 2 {
				name = strings.TrimSpace(parts[1])
			}
			low := strings.ToLower(line)
			if strings.Contains(low, "playback") {
				outputs = append(outputs, name)
			}
			if strings.Contains(low, "capture") {
				inputs = append(inputs, name)
			}
		}
		return outputs, inputs
	}
	pMatches, _ := filepath.Glob("/dev/snd/pcmC*D*p")
	cMatches, _ := filepath.Glob("/dev/snd/pcmC*D*c")
	for _, m := range pMatches {
		outputs = append(outputs, filepath.Base(m))
	}
	for _, m := range cMatches {
		inputs = append(inputs, filepath.Base(m))
	}
	return outputs, inputs
}

// FreeDiskBytesAt returns unprivileged available bytes on the filesystem containing path.
func FreeDiskBytesAt(path string) (uint64, bool) {
	target := existingStatfsTarget(path)
	var st syscall.Statfs_t
	if err := syscall.Statfs(target, &st); err != nil || st.Bsize <= 0 {
		return 0, false
	}
	return uint64(st.Bavail) * uint64(st.Bsize), true
}
