package app

import (
	"encoding/binary"
	"io"
	"net"
	"testing"
)

func startMockADBServer(t *testing.T, handler func(net.Conn)) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				handler(conn)
			}(c)
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

func TestProbeADBPortReadyAuthAndDisabled(t *testing.T) {
	t.Run("CNXN reply reports ready with device banner", func(t *testing.T) {
		port := startMockADBServer(t, func(c net.Conn) {
			var hdr [24]byte
			if _, err := io.ReadFull(c, hdr[:]); err != nil {
				return
			}
			dataLen := binary.LittleEndian.Uint32(hdr[12:16])
			if dataLen > 0 && dataLen < 1024 {
				_, _ = io.CopyN(io.Discard, c, int64(dataLen))
			}
			reply := buildADBPacket(adbCmdCNXN, adbVersion, adbMaxData, []byte("device::ro.product.name=bliss_x86_64;\x00"))
			_, _ = c.Write(reply)
		})
		res := ProbeADBPort(port)
		if res.Status != "ready" {
			t.Fatalf("Status = %q, want ready (res=%+v)", res.Status, res)
		}
		if res.Banner != "device::ro.product.name=bliss_x86_64;" {
			t.Fatalf("Banner = %q", res.Banner)
		}
	})

	t.Run("AUTH reply reports auth_required", func(t *testing.T) {
		port := startMockADBServer(t, func(c net.Conn) {
			var hdr [24]byte
			if _, err := io.ReadFull(c, hdr[:]); err != nil {
				return
			}
			dataLen := binary.LittleEndian.Uint32(hdr[12:16])
			if dataLen > 0 && dataLen < 1024 {
				_, _ = io.CopyN(io.Discard, c, int64(dataLen))
			}
			reply := buildADBPacket(adbCmdAUTH, 1, 0, []byte("token-bytes"))
			_, _ = c.Write(reply)
		})
		res := ProbeADBPort(port)
		if res.Status != "auth_required" {
			t.Fatalf("Status = %q, want auth_required (res=%+v)", res.Status, res)
		}
	})

	t.Run("immediate EOF reports guest_adb_disabled", func(t *testing.T) {
		port := startMockADBServer(t, func(c net.Conn) {
			// Accept and close immediately without writing an ADB header (matches QEMU SLIRP when guest port 5555 is closed).
		})
		res := ProbeADBPort(port)
		if res.Status != "guest_adb_disabled" {
			t.Fatalf("Status = %q, want guest_adb_disabled (res=%+v)", res.Status, res)
		}
	})

	t.Run("closed port reports port_closed", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		port := ln.Addr().(*net.TCPAddr).Port
		_ = ln.Close()
		res := ProbeADBPort(port)
		if res.Status != "port_closed" {
			t.Fatalf("Status = %q, want port_closed (res=%+v)", res.Status, res)
		}
	})
}

func TestSuggestFreeADBPortOddConvention(t *testing.T) {
	used := map[int]bool{5555: true, 5557: true}
	got := suggestFreeADBPort(used, 5555, false)
	if got != 5559 {
		t.Fatalf("suggestFreeADBPort = %d, want 5559", got)
	}
}

func TestParseWMDisplayOutputAndValidateDensity(t *testing.T) {
	raw := "Physical size: 1920x1200\r\nPhysical density: 160\r\nOverride density: 240\r\n"
	info := parseWMDisplayOutput(raw)
	if info.PhysicalSize != "1920x1200" || info.PhysicalDensity != 160 || info.OverrideDensity != 240 || info.EffectiveDPI != 240 {
		t.Fatalf("parseWMDisplayOutput(override) = %+v", info)
	}

	rawBase := "Physical size: 2560x1440\nPhysical density: 160\n"
	base := parseWMDisplayOutput(rawBase)
	if base.PhysicalSize != "2560x1440" || base.OverrideDensity != 0 || base.EffectiveDPI != 160 {
		t.Fatalf("parseWMDisplayOutput(base) = %+v", base)
	}

	if err := validateADBDensity(0); err != nil {
		t.Fatalf("validateADBDensity(0) unexpected err: %v", err)
	}
	if err := validateADBDensity(240); err != nil {
		t.Fatalf("validateADBDensity(240) unexpected err: %v", err)
	}
	for _, bad := range []int{-1, 80, 119, 641, 1000} {
		if err := validateADBDensity(bad); err == nil {
			t.Fatalf("validateADBDensity(%d) should fail", bad)
		}
	}
}
