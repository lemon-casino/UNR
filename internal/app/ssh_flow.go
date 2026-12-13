package app

import (
	"bufio"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/lemon-casino/UNR/internal/host"
)

// SSHProbeResult reports live reachability of a VM's forwarded SSH port.
// Status is one of:
//   - "off": network or SSH port forwarding is disabled
//   - "stopped": VM is not running
//   - "port_closed": 127.0.0.1:<port> refused/timed out (forwarding not active, e.g. restart needed)
//   - "guest_ssh_disabled": host listener accepted TCP, then closed without an SSH banner (macOS Remote Login off or still booting)
//   - "ready": guest sshd replied with an SSH-2.0-... banner
type SSHProbeResult struct {
	Status string `json:"status"`
	Port   int    `json:"port"`
	Banner string `json:"banner,omitempty"`
	Error  string `json:"error,omitempty"`
}

const sshUserFileName = ".lemon-unr-ssh-user"

var safeSSHUserRe = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// sshHostAlias returns a stable ~/.ssh/config Host alias for a VM.
func sshHostAlias(vmName string) string {
	var b strings.Builder
	b.WriteString("lemon-")
	for _, r := range strings.ToLower(strings.TrimSpace(vmName)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	return b.String()
}

// GetVMSSHUser returns the remembered SSH login user for a VM (empty if unset).
func (a *App) GetVMSSHUser(name string) string {
	d, err := a.GetVMDetail(name)
	if err != nil || d.Directory == "" {
		return ""
	}
	b, err := os.ReadFile(filepath.Join(d.Directory, sshUserFileName))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// SetVMSSHUser persists the preferred SSH login user for a VM.
func (a *App) SetVMSSHUser(name, user string) error {
	user = strings.TrimSpace(user)
	if user != "" && !safeSSHUserRe.MatchString(user) {
		return fmt.Errorf("invalid SSH username %q", user)
	}
	d, err := a.GetVMDetail(name)
	if err != nil {
		return err
	}
	if d.Directory == "" {
		return fmt.Errorf("VM directory not found")
	}
	p := filepath.Join(d.Directory, sshUserFileName)
	if user == "" {
		_ = os.Remove(p)
		return nil
	}
	return os.WriteFile(p, []byte(user+"\n"), 0o644)
}

// OpenSSHTerminal launches an interactive Windows Terminal (falling back to
// PowerShell) connected to the VM's forwarded SSH port.
func (a *App) OpenSSHTerminal(name, user string) error {
	d, err := a.GetVMDetail(name)
	if err != nil {
		return err
	}
	if !d.Network || d.SSHPort <= 0 {
		return fmt.Errorf("SSH port forwarding is not enabled for %s", name)
	}
	user = strings.TrimSpace(user)
	if user == "" {
		user = a.GetVMSSHUser(name)
	} else if !safeSSHUserRe.MatchString(user) {
		return fmt.Errorf("invalid SSH username %q", user)
	} else {
		_ = a.SetVMSSHUser(name, user)
	}
	target := "127.0.0.1"
	if user != "" {
		target = user + "@127.0.0.1"
	}
	portStr := fmt.Sprintf("%d", d.SSHPort)
	if runtime.GOOS != "windows" {
		shScript := fmt.Sprintf(
			"ssh -p %s %s; code=$?; if [ $code -ne 0 ]; then printf '\\n[SSH exited with status %%d] Press Enter to close...' \"$code\"; read _; fi",
			shellQuoteSingle(portStr),
			shellQuoteSingle(target),
		)
		if err := host.OpenPOSIXTerminalShell(name, shScript); err != nil {
			return fmt.Errorf("open SSH terminal: %w", err)
		}
		a.emitLog(name, fmt.Sprintf("Opened SSH terminal (%s -p %s)", target, portStr))
		return nil
	}
	var cmd *exec.Cmd
	if wt, err := exec.LookPath("wt.exe"); err == nil {
		cmd = exec.Command(wt, "new-tab", "--title", name, "ssh", "-p", portStr, target)
	} else if ps := host.FindWindowsSystemBinary("powershell.exe", filepath.Join("System32", "WindowsPowerShell", "v1.0", "powershell.exe")); ps != "" {
		cmd = exec.Command(ps, "-NoExit", "-Command", fmt.Sprintf("ssh -p %s %s", portStr, target))
	} else {
		return fmt.Errorf("neither Windows Terminal (wt.exe) nor powershell.exe was found")
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("open SSH terminal: %w", err)
	}
	a.emitLog(name, fmt.Sprintf("Opened SSH terminal (%s -p %s)", target, portStr))
	return nil
}

// WriteSSHConfig idempotently writes or updates a Host block for the VM in
// ~/.ssh/config and returns the configured Host alias (e.g. "reims-macos-tahoe").
func (a *App) WriteSSHConfig(name, user string) (string, error) {
	d, err := a.GetVMDetail(name)
	if err != nil {
		return "", err
	}
	if !d.Network || d.SSHPort <= 0 {
		return "", fmt.Errorf("SSH port forwarding is not enabled for %s", name)
	}
	user = strings.TrimSpace(user)
	if user == "" {
		user = a.GetVMSSHUser(name)
	} else if !safeSSHUserRe.MatchString(user) {
		return "", fmt.Errorf("invalid SSH username %q", user)
	} else {
		_ = a.SetVMSSHUser(name, user)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("locate home directory: %w", err)
	}
	sshDir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		return "", fmt.Errorf("create ~/.ssh: %w", err)
	}
	cfgPath := filepath.Join(sshDir, "config")
	alias := sshHostAlias(name)
	if err := upsertSSHConfigBlock(cfgPath, name, alias, d.SSHPort, user); err != nil {
		return "", err
	}
	a.emitLog(name, fmt.Sprintf("Updated ~/.ssh/config with Host %s (127.0.0.1:%d)", alias, d.SSHPort))
	return alias, nil
}

// OpenVSCodeSSH ensures the VM's Host block is present in ~/.ssh/config and
// launches VS Code (falling back to Cursor) in Remote-SSH mode.
func (a *App) OpenVSCodeSSH(name, user string) error {
	alias, err := a.WriteSSHConfig(name, user)
	if err != nil {
		return err
	}
	var bin string
	for _, cand := range []string{"code.cmd", "code", "cursor.cmd", "cursor"} {
		if p, err := exec.LookPath(cand); err == nil {
			bin = p
			break
		}
	}
	if bin == "" {
		return fmt.Errorf("VS Code or Cursor CLI not found on PATH (Host %s has been written to ~/.ssh/config)", alias)
	}
	cmd := exec.Command(bin, "--remote", "ssh-remote+"+alias)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("launch editor Remote-SSH: %w", err)
	}
	a.emitLog(name, fmt.Sprintf("Launched %s Remote-SSH for %s", filepath.Base(bin), alias))
	return nil
}

func upsertSSHConfigBlock(cfgPath, vmName, alias string, port int, user string) error {
	startMark := fmt.Sprintf("# >>> lemon-unr:%s >>>", vmName)
	endMark := fmt.Sprintf("# <<< lemon-unr:%s <<<", vmName)

	var block strings.Builder
	block.WriteString(startMark)
	block.WriteByte('\n')
	fmt.Fprintf(&block, "Host %s\n", alias)
	block.WriteString("    HostName 127.0.0.1\n")
	fmt.Fprintf(&block, "    Port %d\n", port)
	if user != "" {
		fmt.Fprintf(&block, "    User %s\n", user)
	}
	block.WriteString("    StrictHostKeyChecking accept-new\n")
	block.WriteString(endMark)
	block.WriteByte('\n')

	existingBytes, err := os.ReadFile(cfgPath)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	content := strings.ReplaceAll(string(existingBytes), "\r\n", "\n")

	var updated string
	if si := strings.Index(content, startMark); si >= 0 {
		if ei := strings.Index(content[si:], endMark); ei >= 0 {
			endPos := si + ei + len(endMark)
			if endPos < len(content) && content[endPos] == '\n' {
				endPos++
			}
			updated = content[:si] + block.String() + content[endPos:]
		}
	}
	if updated == "" {
		if content != "" && !strings.HasSuffix(content, "\n") {
			content += "\n"
		}
		if content != "" && !strings.HasSuffix(content, "\n\n") {
			content += "\n"
		}
		updated = content + block.String()
	}
	return os.WriteFile(cfgPath, []byte(updated), 0o600)
}

// ProbeVMSSH performs a fast live reachability check against the VM's forwarded
// SSH port on 127.0.0.1 to distinguish forwarding inactive vs macOS Remote Login off vs ready.
func (a *App) ProbeVMSSH(name string) (SSHProbeResult, error) {
	d, err := a.GetVMDetail(name)
	if err != nil {
		return SSHProbeResult{}, err
	}
	if !d.Network || d.SSHPort <= 0 {
		return SSHProbeResult{Status: "off", Port: d.SSHPort}, nil
	}
	if d.State != "running" {
		return SSHProbeResult{Status: "stopped", Port: d.SSHPort}, nil
	}
	return ProbeSSHPort(d.SSHPort), nil
}

// ProbeSSHPort dials 127.0.0.1:<port> and waits briefly for an OpenSSH server banner.
func ProbeSSHPort(port int) SSHProbeResult {
	if port <= 0 || port > 65535 {
		return SSHProbeResult{Status: "off", Port: port}
	}
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	conn, err := net.DialTimeout("tcp", addr, 1200*time.Millisecond)
	if err != nil {
		return SSHProbeResult{Status: "port_closed", Port: port, Error: err.Error()}
	}
	defer conn.Close()

	_ = conn.SetReadDeadline(time.Now().Add(1500 * time.Millisecond))
	r := bufio.NewReaderSize(conn, 256)
	line, readErr := r.ReadString('\n')
	banner := sanitizeSSHBanner(line)
	if strings.HasPrefix(banner, "SSH-") {
		return SSHProbeResult{Status: "ready", Port: port, Banner: banner}
	}
	res := SSHProbeResult{Status: "guest_ssh_disabled", Port: port}
	if readErr != nil {
		res.Error = readErr.Error()
	}
	return res
}

func sanitizeSSHBanner(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) > 80 {
		s = s[:80]
	}
	var b strings.Builder
	for _, r := range s {
		if r >= 0x20 && r <= 0x7e {
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(b.String())
}

// SyncManagedSSHConfigPort updates the Port line inside an already-existing
// `# >>> lemon-unr:<vm> >>>` block in ~/.ssh/config when the VM's SSH port
// changes. It is a no-op if the user has not written a managed block yet.
func (a *App) SyncManagedSSHConfigPort(name string, newPort int) bool {
	if newPort <= 0 || newPort > 65535 {
		return false
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	cfgPath := filepath.Join(home, ".ssh", "config")
	updated, err := syncManagedSSHConfigPortFile(cfgPath, name, newPort)
	if err != nil || !updated {
		return false
	}
	a.emitLog(name, fmt.Sprintf("Synced existing ~/.ssh/config Host %s to port %d", sshHostAlias(name), newPort))
	return true
}

func syncManagedSSHConfigPortFile(cfgPath, vmName string, newPort int) (bool, error) {
	if newPort <= 0 || newPort > 65535 {
		return false, nil
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		return false, err
	}
	content := strings.ReplaceAll(string(raw), "\r\n", "\n")
	startMark := fmt.Sprintf("# >>> lemon-unr:%s >>>", vmName)
	endMark := fmt.Sprintf("# <<< lemon-unr:%s <<<", vmName)
	si := strings.Index(content, startMark)
	if si < 0 {
		return false, nil
	}
	ei := strings.Index(content[si:], endMark)
	if ei < 0 {
		return false, nil
	}
	blockEnd := si + ei + len(endMark)
	block := content[si:blockEnd]
	lines := strings.Split(block, "\n")
	changed := false
	portFound := false
	wantLine := "    Port " + strconv.Itoa(newPort)
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		fields := strings.Fields(trimmed)
		if len(fields) == 2 && strings.EqualFold(fields[0], "Port") {
			portFound = true
			if trimmed != "Port "+strconv.Itoa(newPort) {
				lines[i] = wantLine
				changed = true
			}
		}
	}
	if !portFound {
		// Insert before endMark.
		if len(lines) >= 2 {
			lines = append(lines[:len(lines)-1], wantLine, lines[len(lines)-1])
			changed = true
		}
	}
	if !changed {
		return false, nil
	}
	updated := content[:si] + strings.Join(lines, "\n") + content[blockEnd:]
	if err := os.WriteFile(cfgPath, []byte(updated), 0o600); err != nil {
		return false, err
	}
	return true, nil
}
