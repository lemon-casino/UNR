//go:build !windows

package host

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// FindWindowsSystemBinary is a no-op stub on non-Windows hosts.
func FindWindowsSystemBinary(name string, _ ...string) string {
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	return ""
}

// OpenFolder shows dir in the platform file manager (dev/preview hosts only).
func OpenFolder(dir string) error {
	info, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("not a directory: %s", dir)
	}
	opener := "xdg-open"
	if runtime.GOOS == "darwin" {
		opener = "open"
	}
	cmd := exec.Command(opener, dir)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

// RevealFile selects the file in a Freedesktop FileManager1 file manager when
// available, falling back to opening the parent directory.
func RevealFile(path string) error {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	info, err := os.Stat(absPath)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return fmt.Errorf("not a file: %s", absPath)
	}
	if runtime.GOOS == "linux" {
		if dbusSend, err := exec.LookPath("dbus-send"); err == nil {
			uri := (&url.URL{Scheme: "file", Path: filepath.ToSlash(absPath)}).String()
			ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
			err := exec.CommandContext(
				ctx,
				dbusSend,
				"--session",
				"--dest=org.freedesktop.FileManager1",
				"--type=method_call",
				"--print-reply",
				"/org/freedesktop/FileManager1",
				"org.freedesktop.FileManager1.ShowItems",
				"array:string:"+uri,
				"string:",
			).Run()
			cancel()
			if err == nil {
				return nil
			}
		}
	}
	return OpenFolder(filepath.Dir(absPath))
}

// OpenPOSIXTerminalShell launches an interactive desktop terminal emulator on
// Linux/macOS running `sh -c <shellScript>`.
func OpenPOSIXTerminalShell(title, shellScript string) error {
	type termSpec struct {
		bin  string
		args func(title, script string) []string
	}
	var candidates []termSpec
	if envTerm := strings.TrimSpace(os.Getenv("TERMINAL")); envTerm != "" {
		candidates = append(candidates, termSpec{
			bin: envTerm,
			args: func(_, s string) []string {
				return []string{"-e", "sh", "-c", s}
			},
		})
	}
	candidates = append(candidates,
		termSpec{"x-terminal-emulator", func(_, s string) []string { return []string{"-e", "sh", "-c", s} }},
		termSpec{"ptyxis", func(_, s string) []string { return []string{"--", "sh", "-c", s} }},
		termSpec{"kgx", func(t, s string) []string { return []string{"--title=" + t, "--", "sh", "-c", s} }},
		termSpec{"gnome-terminal", func(t, s string) []string { return []string{"--title=" + t, "--", "sh", "-c", s} }},
		termSpec{"konsole", func(t, s string) []string { return []string{"-p", "tabtitle=" + t, "-e", "sh", "-c", s} }},
		termSpec{"xfce4-terminal", func(t, s string) []string { return []string{"--title=" + t, "-x", "sh", "-c", s} }},
		termSpec{"kitty", func(t, s string) []string { return []string{"--title", t, "sh", "-c", s} }},
		termSpec{"alacritty", func(t, s string) []string { return []string{"--title", t, "-e", "sh", "-c", s} }},
		termSpec{"wezterm", func(_, s string) []string { return []string{"start", "--", "sh", "-c", s} }},
		termSpec{"foot", func(t, s string) []string { return []string{"--title=" + t, "sh", "-c", s} }},
		termSpec{"tilix", func(t, s string) []string { return []string{"-t", t, "-e", "sh", "-c", s} }},
		termSpec{"mate-terminal", func(t, s string) []string { return []string{"--title=" + t, "-x", "sh", "-c", s} }},
		termSpec{"lxterminal", func(t, s string) []string { return []string{"--title=" + t, "-e", "sh", "-c", s} }},
		termSpec{"xterm", func(t, s string) []string { return []string{"-T", t, "-e", "sh", "-c", s} }},
	)
	for _, c := range candidates {
		binPath, err := exec.LookPath(c.bin)
		if err != nil {
			continue
		}
		cmd := exec.Command(binPath, c.args(title, shellScript)...)
		if err := cmd.Start(); err != nil {
			continue
		}
		go func() { _ = cmd.Wait() }()
		return nil
	}
	return errors.New("no supported Linux terminal emulator found on PATH (tried x-terminal-emulator, ptyxis, kgx, gnome-terminal, konsole, xfce4-terminal, kitty, alacritty, wezterm, foot, xterm)")
}
