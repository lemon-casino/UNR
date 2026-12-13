//go:build linux

package host

import (
	"bytes"
	"context"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func CanCopyFileToClipboard() bool {
	if strings.TrimSpace(os.Getenv("WAYLAND_DISPLAY")) != "" {
		if _, err := exec.LookPath("wl-copy"); err == nil {
			return true
		}
	}
	if strings.TrimSpace(os.Getenv("DISPLAY")) != "" {
		if _, err := exec.LookPath("xclip"); err == nil {
			return true
		}
	}
	return false
}

func CopyFileToClipboard(path string) error {
	abs, err := filepath.Abs(strings.TrimSpace(path))
	if err != nil {
		return err
	}
	if _, err := os.Stat(abs); err != nil {
		return err
	}
	uri := (&url.URL{Scheme: "file", Path: filepath.ToSlash(abs)}).String() + "\r\n"
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()

	if strings.TrimSpace(os.Getenv("WAYLAND_DISPLAY")) != "" {
		if bin, err := exec.LookPath("wl-copy"); err == nil {
			cmd := exec.CommandContext(ctx, bin, "--type", "text/uri-list")
			cmd.Stdin = bytes.NewReader([]byte(uri))
			cmd.Stdout = nil
			cmd.Stderr = nil
			return cmd.Run()
		}
	}
	if strings.TrimSpace(os.Getenv("DISPLAY")) != "" {
		if bin, err := exec.LookPath("xclip"); err == nil {
			cmd := exec.CommandContext(ctx, bin, "-selection", "clipboard", "-t", "text/uri-list", "-i")
			cmd.Stdin = bytes.NewReader([]byte(uri))
			cmd.Stdout = nil
			cmd.Stderr = nil
			return cmd.Run()
		}
	}
	return errors.New("copying files to clipboard on Linux requires wl-copy (Wayland) or xclip (X11)")
}
