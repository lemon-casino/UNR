package app

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/lemon-casino/UNR/internal/host"
)

const (
	defaultADBPort = 5555
	adbCmdCNXN     = 0x4e584e43 // "CNXN"
	adbCmdAUTH     = 0x48545541 // "AUTH"
	adbVersion     = 0x01000000
	adbMaxData     = 0x00001000
)

// ADBProbeResult reports live reachability of an Android VM's forwarded ADB port.
// Status is one of:
//   - "off": network or ADB port forwarding is disabled
//   - "stopped": VM is not running
//   - "port_closed": 127.0.0.1:<port> refused/timed out (forwarding not active, e.g. restart needed)
//   - "guest_adb_disabled": host listener accepted TCP, then closed without an ADB CNXN/AUTH reply (Android still booting or adbd TCP 5555 off)
//   - "auth_required": guest adbd replied with AUTH (USB/network debugging authorization dialog required on first adb connect)
//   - "ready": guest adbd replied with CNXN
type ADBProbeResult struct {
	Status       string `json:"status"`
	Port         int    `json:"port"`
	Banner       string `json:"banner,omitempty"`
	ADBAvailable bool   `json:"adb_available"`
	Error        string `json:"error,omitempty"`
}

func isHostADBInstalled() bool {
	if _, err := exec.LookPath("adb.exe"); err == nil {
		return true
	}
	_, err := exec.LookPath("adb")
	return err == nil
}

// SuggestADBPort returns the next unused TCP port >= 5555 (following Android's
// odd-port convention: 5555, 5557, 5559, ...) that does not collide with any
// other VM's SSH/ADB/port-forward rules, local Lemon-UNR services, or active
// host TCP listeners.
func (a *App) SuggestADBPort(excludeVM string) int {
	ctx := a.baseCtx()
	_, usedTCP := a.collectOtherVMPorts(ctx, excludeVM)
	for p := range a.reservedServicePorts() {
		usedTCP[p] = true
	}
	return suggestFreeADBPort(usedTCP, defaultADBPort, true)
}

func suggestFreeADBPort(used map[int]bool, start int, checkHost bool) int {
	if start < 1024 || start > 65535 {
		start = defaultADBPort
	}
	isFree := func(p int) bool {
		if used[p] {
			return false
		}
		if !checkHost {
			return true
		}
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p))
		if err != nil {
			return false
		}
		_ = ln.Close()
		return true
	}
	for p := start; p <= 65535; p += 2 {
		if isFree(p) {
			return p
		}
	}
	for p := start + 1; p <= 65535; p += 2 {
		if isFree(p) {
			return p
		}
	}
	return start
}

// ProbeVMADB performs a fast live reachability check against an Android VM's
// forwarded ADB port on 127.0.0.1 using a native ADB CNXN handshake (no external
// adb binary required).
func (a *App) ProbeVMADB(name string) (ADBProbeResult, error) {
	d, err := a.GetVMDetail(name)
	if err != nil {
		return ADBProbeResult{}, err
	}
	adbInstalled := isHostADBInstalled()
	if !d.Network || d.NetworkMode == "bridge" || d.ADBPort <= 0 {
		return ADBProbeResult{Status: "off", Port: d.ADBPort, ADBAvailable: adbInstalled}, nil
	}
	if d.State != "running" {
		return ADBProbeResult{Status: "stopped", Port: d.ADBPort, ADBAvailable: adbInstalled}, nil
	}
	res := ProbeADBPort(d.ADBPort)
	res.ADBAvailable = adbInstalled
	return res, nil
}

// ProbeADBPort dials 127.0.0.1:<port>, sends an ADB CNXN probe packet, and
// classifies the guest adbd response into ready / auth_required / guest_adb_disabled / port_closed.
func ProbeADBPort(port int) ADBProbeResult {
	adbInstalled := isHostADBInstalled()
	if port <= 0 || port > 65535 {
		return ADBProbeResult{Status: "off", Port: port, ADBAvailable: adbInstalled}
	}
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	conn, err := net.DialTimeout("tcp", addr, 1200*time.Millisecond)
	if err != nil {
		return ADBProbeResult{Status: "port_closed", Port: port, ADBAvailable: adbInstalled, Error: err.Error()}
	}
	defer conn.Close()

	_ = conn.SetDeadline(time.Now().Add(1500 * time.Millisecond))
	payload := []byte("host::lemon-unr\x00")
	pkt := buildADBPacket(adbCmdCNXN, adbVersion, adbMaxData, payload)
	if _, err := conn.Write(pkt); err != nil {
		return ADBProbeResult{Status: "guest_adb_disabled", Port: port, ADBAvailable: adbInstalled, Error: err.Error()}
	}

	var hdr [24]byte
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		return ADBProbeResult{Status: "guest_adb_disabled", Port: port, ADBAvailable: adbInstalled, Error: err.Error()}
	}
	cmd := binary.LittleEndian.Uint32(hdr[0:4])
	dataLen := binary.LittleEndian.Uint32(hdr[12:16])
	magic := binary.LittleEndian.Uint32(hdr[20:24])
	if magic != (cmd ^ 0xffffffff) {
		return ADBProbeResult{Status: "guest_adb_disabled", Port: port, ADBAvailable: adbInstalled, Error: "unexpected non-ADB protocol reply"}
	}

	switch cmd {
	case adbCmdCNXN:
		banner := ""
		if dataLen > 0 {
			n := int(dataLen)
			if n > 256 {
				n = 256
			}
			buf := make([]byte, n)
			if readN, _ := io.ReadFull(conn, buf); readN > 0 {
				banner = sanitizeADBBanner(string(buf[:readN]))
			}
		}
		return ADBProbeResult{Status: "ready", Port: port, Banner: banner, ADBAvailable: adbInstalled}
	case adbCmdAUTH:
		return ADBProbeResult{Status: "auth_required", Port: port, ADBAvailable: adbInstalled}
	default:
		return ADBProbeResult{Status: "guest_adb_disabled", Port: port, ADBAvailable: adbInstalled}
	}
}

func buildADBPacket(cmd, arg0, arg1 uint32, payload []byte) []byte {
	var sum uint32
	for _, b := range payload {
		sum += uint32(b)
	}
	buf := make([]byte, 24+len(payload))
	binary.LittleEndian.PutUint32(buf[0:4], cmd)
	binary.LittleEndian.PutUint32(buf[4:8], arg0)
	binary.LittleEndian.PutUint32(buf[8:12], arg1)
	binary.LittleEndian.PutUint32(buf[12:16], uint32(len(payload)))
	binary.LittleEndian.PutUint32(buf[16:20], sum)
	binary.LittleEndian.PutUint32(buf[20:24], cmd^0xffffffff)
	copy(buf[24:], payload)
	return buf
}

func sanitizeADBBanner(raw string) string {
	s := strings.TrimRight(raw, "\x00\r\n ")
	if len(s) > 120 {
		s = s[:120]
	}
	var b strings.Builder
	for _, r := range s {
		if r >= 0x20 && r <= 0x7e {
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(b.String())
}

// OpenADBTerminal launches Windows Terminal (falling back to PowerShell) and
// runs `adb connect 127.0.0.1:<port>` followed by `adb -s 127.0.0.1:<port> shell`.
// If Android Platform Tools (`adb`) are not installed on PATH, the terminal still
// opens with concise installation instructions.
func (a *App) OpenADBTerminal(name string) error {
	d, err := a.GetVMDetail(name)
	if err != nil {
		return err
	}
	if !d.Network || d.NetworkMode == "bridge" || d.ADBPort <= 0 {
		return fmt.Errorf("ADB port forwarding is not enabled for %s", name)
	}
	endpoint := fmt.Sprintf("127.0.0.1:%d", d.ADBPort)
	script := fmt.Sprintf(
		"$ep = '%s'; if (Get-Command adb -ErrorAction SilentlyContinue) { Write-Host ('Connecting ADB: ' + $ep); adb connect $ep; if ($LASTEXITCODE -eq 0) { adb -s $ep shell } } else { Write-Host 'Android Platform Tools (adb) not found on PATH.' -ForegroundColor Yellow; Write-Host 'Install via: winget install Google.PlatformTools'; Write-Host ('Then run: adb connect ' + $ep) }",
		endpoint,
	)
	ps := host.FindWindowsSystemBinary("powershell.exe", filepath.Join("System32", "WindowsPowerShell", "v1.0", "powershell.exe"))
	if ps == "" {
		ps = "powershell.exe"
	}
	var cmd *exec.Cmd
	if wt, err := exec.LookPath("wt.exe"); err == nil {
		cmd = exec.Command(wt, "new-tab", "--title", name+" (ADB)", ps, "-NoExit", "-Command", script)
	} else if _, err := exec.LookPath(ps); err == nil {
		cmd = exec.Command(ps, "-NoExit", "-Command", script)
	} else {
		return fmt.Errorf("neither Windows Terminal (wt.exe) nor powershell.exe was found")
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("open ADB terminal: %w", err)
	}
	a.emitLog(name, fmt.Sprintf("Opened ADB terminal (adb connect %s)", endpoint))
	return nil
}

// ADBDisplayInfo reports Android's live WindowManager size and DPI density via ADB.
type ADBDisplayInfo struct {
	PhysicalSize    string `json:"physical_size"`
	OverrideSize    string `json:"override_size,omitempty"`
	PhysicalDensity int    `json:"physical_density"`
	OverrideDensity int    `json:"override_density,omitempty"`
	EffectiveDPI    int    `json:"effective_dpi"`
}

func resolveHostADBBinary() (string, error) {
	if p, err := exec.LookPath("adb.exe"); err == nil {
		return p, nil
	}
	if p, err := exec.LookPath("adb"); err == nil {
		return p, nil
	}
	return "", errors.New("adb CLI not found on PATH (install with: winget install Google.PlatformTools)")
}

func runHostADB(ctx context.Context, bin string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	hideADBProcWindow(cmd)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func parseWMDisplayOutput(raw string) ADBDisplayInfo {
	var info ADBDisplayInfo
	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "Physical size:"):
			info.PhysicalSize = strings.TrimSpace(strings.TrimPrefix(line, "Physical size:"))
		case strings.HasPrefix(line, "Override size:"):
			info.OverrideSize = strings.TrimSpace(strings.TrimPrefix(line, "Override size:"))
		case strings.HasPrefix(line, "Physical density:"):
			if v, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "Physical density:"))); err == nil && v > 0 {
				info.PhysicalDensity = v
			}
		case strings.HasPrefix(line, "Override density:"):
			if v, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "Override density:"))); err == nil && v > 0 {
				info.OverrideDensity = v
			}
		}
	}
	if info.OverrideDensity > 0 {
		info.EffectiveDPI = info.OverrideDensity
	} else {
		info.EffectiveDPI = info.PhysicalDensity
	}
	return info
}

func validateADBDensity(dpi int) error {
	if dpi == 0 {
		return nil
	}
	if dpi < 120 || dpi > 640 {
		return fmt.Errorf("DPI must be 0 (reset) or between 120 and 640, got %d", dpi)
	}
	return nil
}

func (a *App) resolveRunningADBEndpoint(name string) (string, string, error) {
	d, err := a.GetVMDetail(name)
	if err != nil {
		return "", "", err
	}
	if !d.Network || d.NetworkMode == "bridge" || d.ADBPort <= 0 {
		return "", "", fmt.Errorf("ADB port forwarding is not enabled for %s", name)
	}
	if d.State != "running" {
		return "", "", fmt.Errorf("VM %q is not running", name)
	}
	bin, err := resolveHostADBBinary()
	if err != nil {
		return "", "", err
	}
	return bin, fmt.Sprintf("127.0.0.1:%d", d.ADBPort), nil
}

// GetVMADBDisplay reads Android's live display resolution and DPI density via `adb shell wm size; wm density`.
func (a *App) GetVMADBDisplay(name string) (ADBDisplayInfo, error) {
	bin, endpoint, err := a.resolveRunningADBEndpoint(name)
	if err != nil {
		return ADBDisplayInfo{}, err
	}
	ctx, cancel := context.WithTimeout(a.baseCtx(), 5*time.Second)
	defer cancel()
	_, _ = runHostADB(ctx, bin, "connect", endpoint)
	out, err := runHostADB(ctx, bin, "-s", endpoint, "shell", "wm size; wm density")
	if err != nil {
		if out != "" {
			return ADBDisplayInfo{}, fmt.Errorf("adb display query failed: %s", out)
		}
		return ADBDisplayInfo{}, fmt.Errorf("adb display query failed: %w", err)
	}
	return parseWMDisplayOutput(out), nil
}

// SetVMADBDensity adjusts Android's live UI scaling DPI via `adb shell wm density <dpi|reset>`.
// Passing dpi=0 resets to the physical display density; non-zero values must be within 120..640.
// Android persists the override automatically across reboots and applies it immediately.
func (a *App) SetVMADBDensity(name string, dpi int) (ADBDisplayInfo, error) {
	if err := validateADBDensity(dpi); err != nil {
		return ADBDisplayInfo{}, err
	}
	bin, endpoint, err := a.resolveRunningADBEndpoint(name)
	if err != nil {
		return ADBDisplayInfo{}, err
	}
	ctx, cancel := context.WithTimeout(a.baseCtx(), 6*time.Second)
	defer cancel()
	_, _ = runHostADB(ctx, bin, "connect", endpoint)
	arg := "reset"
	if dpi > 0 {
		arg = strconv.Itoa(dpi)
	}
	out, err := runHostADB(ctx, bin, "-s", endpoint, "shell", "wm density "+arg+"; wm size; wm density")
	if err != nil {
		if out != "" {
			return ADBDisplayInfo{}, fmt.Errorf("adb set density failed: %s", out)
		}
		return ADBDisplayInfo{}, fmt.Errorf("adb set density failed: %w", err)
	}
	info := parseWMDisplayOutput(out)
	a.emitLog(name, fmt.Sprintf("[adb] display density -> %s (size=%s, effective=%d dpi)", arg, info.PhysicalSize, info.EffectiveDPI))
	return info, nil
}
