package qmp

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// DefaultNetdevID is the QEMU SLIRP netdev ID created by upstream reims-ctl
// (`-netdev user,id=net0,ipv6=off,...`, crates/reims-ctl/src/qemu.rs:619).
const DefaultNetdevID = "net0"

var reSafeNetdevID = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// UsernetForward describes one active hostfwd entry reported by QEMU's
// `info usernet` HMP command.
type UsernetForward struct {
	Protocol  string `json:"protocol"`  // "tcp" | "udp"
	BindAddr  string `json:"bind_addr"` // "127.0.0.1" | "0.0.0.0"
	HostPort  int    `json:"host_port"`
	GuestPort int    `json:"guest_port"`
}

// NormalizeForwardBindAddr validates and normalizes a port-forwarding bind address.
// Only loopback (127.0.0.1) and all-interfaces (0.0.0.0) are accepted.
func NormalizeForwardBindAddr(addr string) (string, error) {
	switch strings.TrimSpace(addr) {
	case "", "127.0.0.1", "localhost":
		return "127.0.0.1", nil
	case "0.0.0.0", "*":
		return "0.0.0.0", nil
	default:
		return "", fmt.Errorf("unsupported bind address %q (use 127.0.0.1 or 0.0.0.0)", addr)
	}
}

// NormalizeForwardProtocol validates and normalizes a port-forwarding protocol.
func NormalizeForwardProtocol(proto string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(proto)) {
	case "", "tcp":
		return "tcp", nil
	case "udp":
		return "udp", nil
	default:
		return "", fmt.Errorf("unsupported protocol %q (use tcp or udp)", proto)
	}
}

func normalizeNetdevID(id string) (string, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return DefaultNetdevID, nil
	}
	if !reSafeNetdevID.MatchString(id) {
		return "", fmt.Errorf("invalid netdev id %q", id)
	}
	return id, nil
}

// FormatHostfwdAddSpec builds a validated QEMU SLIRP hostfwd_add rule string:
// `<proto>:<bindAddr>:<hostPort>-:<guestPort>`.
func FormatHostfwdAddSpec(proto, bindAddr string, hostPort, guestPort int) (string, error) {
	p, err := NormalizeForwardProtocol(proto)
	if err != nil {
		return "", err
	}
	b, err := NormalizeForwardBindAddr(bindAddr)
	if err != nil {
		return "", err
	}
	if hostPort < 1 || hostPort > 65535 {
		return "", fmt.Errorf("host port %d out of range (1-65535)", hostPort)
	}
	if guestPort < 1 || guestPort > 65535 {
		return "", fmt.Errorf("guest port %d out of range (1-65535)", guestPort)
	}
	return fmt.Sprintf("%s:%s:%d-:%d", p, b, hostPort, guestPort), nil
}

// FormatHostfwdRemoveSpec builds a validated QEMU SLIRP hostfwd_remove rule string:
// `<proto>:<bindAddr>:<hostPort>`.
func FormatHostfwdRemoveSpec(proto, bindAddr string, hostPort int) (string, error) {
	p, err := NormalizeForwardProtocol(proto)
	if err != nil {
		return "", err
	}
	b, err := NormalizeForwardBindAddr(bindAddr)
	if err != nil {
		return "", err
	}
	if hostPort < 1 || hostPort > 65535 {
		return "", fmt.Errorf("host port %d out of range (1-65535)", hostPort)
	}
	return fmt.Sprintf("%s:%s:%d", p, b, hostPort), nil
}

// HumanMonitorCommand runs a QEMU HMP command over QMP and returns its string reply.
func (c *Conn) HumanMonitorCommand(commandLine string) (string, error) {
	raw, err := c.Query("human-monitor-command", map[string]any{
		"command-line": commandLine,
	})
	if err != nil {
		return "", err
	}
	var out string
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", fmt.Errorf("decode human-monitor-command output: %w", err)
	}
	return out, nil
}

// HostfwdAdd dynamically adds a SLIRP host-to-guest port forward on netdevID
// (default "net0") of a running QEMU instance.
func (c *Conn) HostfwdAdd(netdevID, proto, bindAddr string, hostPort, guestPort int) error {
	id, err := normalizeNetdevID(netdevID)
	if err != nil {
		return err
	}
	spec, err := FormatHostfwdAddSpec(proto, bindAddr, hostPort, guestPort)
	if err != nil {
		return err
	}
	out, err := c.HumanMonitorCommand(fmt.Sprintf("hostfwd_add %s %s", id, spec))
	if err != nil {
		return err
	}
	if msg := strings.TrimSpace(out); msg != "" {
		return fmt.Errorf("hostfwd_add %s: %s", spec, msg)
	}
	return nil
}

// HostfwdRemove dynamically removes a SLIRP host-to-guest port forward on
// netdevID (default "net0") of a running QEMU instance.
func (c *Conn) HostfwdRemove(netdevID, proto, bindAddr string, hostPort int) error {
	id, err := normalizeNetdevID(netdevID)
	if err != nil {
		return err
	}
	spec, err := FormatHostfwdRemoveSpec(proto, bindAddr, hostPort)
	if err != nil {
		return err
	}
	out, err := c.HumanMonitorCommand(fmt.Sprintf("hostfwd_remove %s %s", id, spec))
	if err != nil {
		return err
	}
	if msg := strings.TrimSpace(out); msg != "" {
		return fmt.Errorf("hostfwd_remove %s: %s", spec, msg)
	}
	return nil
}

// InfoUsernet queries QEMU SLIRP's `info usernet` and returns active HOST_FORWARD entries.
func (c *Conn) InfoUsernet() ([]UsernetForward, error) {
	out, err := c.HumanMonitorCommand("info usernet")
	if err != nil {
		return nil, err
	}
	return ParseInfoUsernet(out), nil
}

// ParseInfoUsernet extracts active TCP/UDP HOST_FORWARD rows from QEMU's `info usernet` text.
// Example rows:
//
//	TCP[HOST_FORWARD]  14       127.0.0.1  2222       10.0.2.15    22     0     0
//	TCP[HOST_FORWARD]  15               *  3000       10.0.2.15  3000     0     0
//	UDP[HOST_FORWARD]  16       127.0.0.1  5353       10.0.2.15  5353     0     0
func ParseInfoUsernet(output string) []UsernetForward {
	var out []UsernetForward
	for _, rawLine := range strings.Split(output, "\n") {
		fields := strings.Fields(strings.TrimSpace(rawLine))
		if len(fields) < 6 {
			continue
		}
		var proto string
		switch strings.ToUpper(fields[0]) {
		case "TCP[HOST_FORWARD]":
			proto = "tcp"
		case "UDP[HOST_FORWARD]":
			proto = "udp"
		default:
			continue
		}
		// Column layout: Protocol[State] FD SourceAddr SourcePort DestAddr DestPort [RecvQ SendQ]
		srcAddr := fields[2]
		if srcAddr == "*" || srcAddr == "0.0.0.0" {
			srcAddr = "0.0.0.0"
		}
		hostPort, err1 := strconv.Atoi(fields[3])
		guestPort, err2 := strconv.Atoi(fields[5])
		if err1 != nil || err2 != nil || hostPort < 1 || hostPort > 65535 || guestPort < 1 || guestPort > 65535 {
			continue
		}
		out = append(out, UsernetForward{
			Protocol:  proto,
			BindAddr:  srcAddr,
			HostPort:  hostPort,
			GuestPort: guestPort,
		})
	}
	return out
}

// DialSocketWithRetry dials a VM's QMP AF_UNIX socket, retrying until timeout
// while QEMU finishes creating the socket right after launch. Re-resolves
// SocketPath on each attempt so sockets created under %TEMP%\reims-ctl\*.qmp
// are picked up as soon as QEMU binds them.
func DialSocketWithRetry(ctx context.Context, vmDir string, timeout time.Duration) (*Conn, error) {
	deadline := time.Now().Add(timeout)
	var lastErr error
	for {
		c, err := Dial(ctx, "unix", SocketPath(vmDir))
		if err == nil {
			return c, nil
		}
		lastErr = err
		if timeout <= 0 || time.Now().After(deadline) {
			return nil, lastErr
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
}

// HostfwdAdd connects to the VM's QMP socket and adds a single port forward.
func HostfwdAdd(ctx context.Context, vmDir, proto, bindAddr string, hostPort, guestPort int) error {
	c, err := Dial(ctx, "unix", SocketPath(vmDir))
	if err != nil {
		return err
	}
	defer c.Close()
	return c.HostfwdAdd(DefaultNetdevID, proto, bindAddr, hostPort, guestPort)
}

// HostfwdRemove connects to the VM's QMP socket and removes a single port forward.
func HostfwdRemove(ctx context.Context, vmDir, proto, bindAddr string, hostPort int) error {
	c, err := Dial(ctx, "unix", SocketPath(vmDir))
	if err != nil {
		return err
	}
	defer c.Close()
	return c.HostfwdRemove(DefaultNetdevID, proto, bindAddr, hostPort)
}

// InfoUsernet connects to the VM's QMP socket and lists active SLIRP host forwards.
func InfoUsernet(ctx context.Context, vmDir string) ([]UsernetForward, error) {
	c, err := Dial(ctx, "unix", SocketPath(vmDir))
	if err != nil {
		return nil, err
	}
	defer c.Close()
	return c.InfoUsernet()
}
