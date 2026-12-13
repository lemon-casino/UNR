//go:build linux

package guesttools

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

type linuxClipBackend int

const (
	linuxClipMem linuxClipBackend = iota
	linuxClipWayland
	linuxClipXclip
	linuxClipXsel
)

type OSClipboard struct {
	mu         sync.Mutex
	kind       ClipKind
	data       []byte
	files      []string
	seq        uint32
	lastDigest string
}

func detectLinuxClipBackend() linuxClipBackend {
	if strings.TrimSpace(os.Getenv("WAYLAND_DISPLAY")) != "" {
		if _, err1 := exec.LookPath("wl-paste"); err1 == nil {
			if _, err2 := exec.LookPath("wl-copy"); err2 == nil {
				return linuxClipWayland
			}
		}
	}
	if strings.TrimSpace(os.Getenv("DISPLAY")) != "" {
		if _, err := exec.LookPath("xclip"); err == nil {
			return linuxClipXclip
		}
		if _, err := exec.LookPath("xsel"); err == nil {
			return linuxClipXsel
		}
	}
	return linuxClipMem
}

func computeLinuxClipDigest(kind ClipKind, data []byte, files []string) string {
	if kind == ClipEmpty && len(data) == 0 && len(files) == 0 {
		return ""
	}
	h := sha256.New()
	h.Write([]byte(kind))
	h.Write([]byte{0})
	h.Write(data)
	h.Write([]byte{0})
	for _, f := range files {
		h.Write([]byte(f))
		h.Write([]byte{'\n'})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func parseURIListFiles(raw []byte) []string {
	var out []string
	seen := make(map[string]bool)
	for _, line := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || line == "copy" || line == "cut" {
			continue
		}
		if !strings.HasPrefix(strings.ToLower(line), "file://") {
			continue
		}
		u, err := url.Parse(line)
		if err != nil || (u.Host != "" && !strings.EqualFold(u.Host, "localhost")) {
			continue
		}
		p := filepath.Clean(u.Path)
		if p == "" || !filepath.IsAbs(p) || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}

func encodeURIListFiles(paths []string) []byte {
	var b strings.Builder
	for _, p := range paths {
		abs, err := filepath.Abs(p)
		if err != nil {
			continue
		}
		u := url.URL{Scheme: "file", Path: filepath.ToSlash(abs)}
		b.WriteString(u.String())
		b.WriteString("\r\n")
	}
	return []byte(b.String())
}

func runClipReadCmd(name string, args ...string) ([]byte, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 900*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = nil
	if err := cmd.Run(); err != nil {
		return nil, false
	}
	return out.Bytes(), true
}

// runClipWriteCmd pipes data to stdin WITHOUT capturing stdout/stderr pipes:
// xclip and wl-copy fork background selection-owner processes that keep inherited
// fds open, which would hang cmd.Wait() if Go attached stdout/stderr pipes.
func runClipWriteCmd(data []byte, name string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = bytes.NewReader(data)
	cmd.Stdout = nil
	cmd.Stderr = nil
	return cmd.Run()
}

func (c *OSClipboard) refreshFromSystemLocked(backend linuxClipBackend) {
	var (
		newKind  ClipKind
		newData  []byte
		newFiles []string
	)

	switch backend {
	case linuxClipWayland:
		typesRaw, ok := runClipReadCmd("wl-paste", "--list-types")
		if ok {
			types := strings.ToLower(string(typesRaw))
			if strings.Contains(types, "text/uri-list") {
				if raw, rok := runClipReadCmd("wl-paste", "--no-newline", "--type", "text/uri-list"); rok {
					newFiles = parseURIListFiles(raw)
				}
			}
			if strings.Contains(types, "image/png") {
				if raw, rok := runClipReadCmd("wl-paste", "--type", "image/png"); rok {
					if trimmed, tok := TrimPNG(raw); tok {
						newKind = ClipPNG
						newData = trimmed
					}
				}
			}
			if newKind == ClipEmpty && (strings.Contains(types, "text/plain") || strings.Contains(types, "utf8_string")) {
				if raw, rok := runClipReadCmd("wl-paste", "--no-newline", "--type", "text/plain;charset=utf-8"); rok {
					newKind = ClipText
					newData = raw
				} else if raw, rok := runClipReadCmd("wl-paste", "--no-newline"); rok {
					newKind = ClipText
					newData = raw
				}
			}
		}
	case linuxClipXclip:
		typesRaw, ok := runClipReadCmd("xclip", "-selection", "clipboard", "-t", "TARGETS", "-o")
		if ok {
			types := strings.ToLower(string(typesRaw))
			if strings.Contains(types, "text/uri-list") {
				if raw, rok := runClipReadCmd("xclip", "-selection", "clipboard", "-t", "text/uri-list", "-o"); rok {
					newFiles = parseURIListFiles(raw)
				}
			}
			if strings.Contains(types, "image/png") {
				if raw, rok := runClipReadCmd("xclip", "-selection", "clipboard", "-t", "image/png", "-o"); rok {
					if trimmed, tok := TrimPNG(raw); tok {
						newKind = ClipPNG
						newData = trimmed
					}
				}
			}
			if newKind == ClipEmpty && (strings.Contains(types, "utf8_string") || strings.Contains(types, "text/plain") || strings.Contains(types, "string")) {
				if raw, rok := runClipReadCmd("xclip", "-selection", "clipboard", "-t", "UTF8_STRING", "-o"); rok {
					newKind = ClipText
					newData = raw
				} else if raw, rok := runClipReadCmd("xclip", "-selection", "clipboard", "-o"); rok {
					newKind = ClipText
					newData = raw
				}
			}
		}
	case linuxClipXsel:
		if raw, rok := runClipReadCmd("xsel", "--clipboard", "--output"); rok {
			newKind = ClipText
			newData = raw
		}
	}

	digest := computeLinuxClipDigest(newKind, newData, newFiles)
	if digest != c.lastDigest {
		c.kind = newKind
		c.data = newData
		c.files = newFiles
		c.lastDigest = digest
		c.seq++
	}
}

func (c *OSClipboard) SequenceNumber() uint32 {
	c.mu.Lock()
	defer c.mu.Unlock()
	if b := detectLinuxClipBackend(); b != linuxClipMem {
		c.refreshFromSystemLocked(b)
	}
	return c.seq
}

func (c *OSClipboard) ReadText() (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if b := detectLinuxClipBackend(); b != linuxClipMem {
		c.refreshFromSystemLocked(b)
	}
	if c.kind != ClipText {
		return "", nil
	}
	return string(c.data), nil
}

func (c *OSClipboard) WriteText(text string) error {
	_, err := c.writeClipboard(ClipPayload{Kind: ClipText, Data: []byte(text)}, nil)
	return err
}

func (c *OSClipboard) Read() (ClipPayload, error) {
	payload, _, err := c.readClipboard(true, true)
	return payload, err
}

func (c *OSClipboard) readClipboard(wantImage, wantFiles bool) (ClipPayload, uint32, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if b := detectLinuxClipBackend(); b != linuxClipMem {
		c.refreshFromSystemLocked(b)
	}
	var content ClipPayload
	if wantImage || c.kind != ClipPNG {
		content = ClipPayload{Kind: c.kind, Data: slices.Clone(c.data)}
	}
	if wantFiles {
		content = withClipboardFiles(slices.Clone(c.files), content)
	}
	return content, c.seq, nil
}

func (c *OSClipboard) WritePNG(pngBytes []byte) error {
	_, err := c.writeClipboard(ClipPayload{Kind: ClipPNG, Data: pngBytes}, nil)
	return err
}

func (c *OSClipboard) writeClipboard(payload ClipPayload, baseSeq *uint32) (uint32, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	backend := detectLinuxClipBackend()
	if backend != linuxClipMem {
		c.refreshFromSystemLocked(backend)
	}
	if baseSeq != nil && c.seq != *baseSeq {
		return c.seq, errClipboardConflict
	}

	files := slices.Clone(payload.Files)
	content := payload
	if payload.Kind == ClipFiles {
		content = ClipPayload{}
		if payload.companion != nil {
			content = *payload.companion
		}
	}

	if backend != linuxClipMem {
		if err := writeLinuxSystemClipboard(backend, files, content); err != nil {
			return c.seq, err
		}
	}

	c.files = files
	c.kind = content.Kind
	c.data = slices.Clone(content.Data)
	c.lastDigest = computeLinuxClipDigest(c.kind, c.data, c.files)
	c.seq++
	return c.seq, nil
}

func writeLinuxSystemClipboard(backend linuxClipBackend, files []string, content ClipPayload) error {
	if len(files) > 0 {
		uriBytes := encodeURIListFiles(files)
		switch backend {
		case linuxClipWayland:
			return runClipWriteCmd(uriBytes, "wl-copy", "--type", "text/uri-list")
		case linuxClipXclip:
			return runClipWriteCmd(uriBytes, "xclip", "-selection", "clipboard", "-t", "text/uri-list", "-i")
		}
	}
	switch content.Kind {
	case ClipPNG:
		switch backend {
		case linuxClipWayland:
			return runClipWriteCmd(content.Data, "wl-copy", "--type", "image/png")
		case linuxClipXclip:
			return runClipWriteCmd(content.Data, "xclip", "-selection", "clipboard", "-t", "image/png", "-i")
		}
	case ClipText:
		switch backend {
		case linuxClipWayland:
			if len(content.Data) == 0 {
				return runClipWriteCmd(nil, "wl-copy", "--clear")
			}
			return runClipWriteCmd(content.Data, "wl-copy", "--type", "text/plain;charset=utf-8")
		case linuxClipXclip:
			return runClipWriteCmd(content.Data, "xclip", "-selection", "clipboard", "-t", "UTF8_STRING", "-i")
		case linuxClipXsel:
			if len(content.Data) == 0 {
				return runClipWriteCmd(nil, "xsel", "--clipboard", "--clear")
			}
			return runClipWriteCmd(content.Data, "xsel", "--clipboard", "--input")
		}
	}
	return nil
}
