package guesttools

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestBuildLinuxToolsISO(t *testing.T) {
	dst := filepath.Join(t.TempDir(), "guest-tools-linux.iso")
	cfg := VMConfig{
		VMName: "fedora-test",
		Token:  "test-secret-token-123456",
		Port:   19847,
	}
	if err := BuildLinuxToolsISO(dst, cfg); err != nil {
		t.Fatalf("BuildLinuxToolsISO: %v", err)
	}
	raw, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("read ISO: %v", err)
	}
	if len(raw)%isoSector != 0 || len(raw) < 26*isoSector {
		t.Fatalf("unexpected ISO size %d", len(raw))
	}
	pvd := raw[16*isoSector : 17*isoSector]
	if pvd[0] != 1 || string(pvd[1:6]) != "CD001" {
		t.Fatalf("invalid PVD header: %x %q", pvd[0], string(pvd[1:6]))
	}
	if vol := string(bytes.TrimRight(pvd[40:72], " ")); vol != LinuxToolsVolumeName {
		t.Fatalf("PVD volume ID = %q, want %q", vol, LinuxToolsVolumeName)
	}
	svd := raw[17*isoSector : 18*isoSector]
	if svd[0] != 2 || string(svd[1:6]) != "CD001" || !bytes.Equal(svd[88:91], []byte{0x25, 0x2F, 0x45}) {
		t.Fatalf("invalid Joliet SVD")
	}
	if !bytes.Contains(raw, []byte("REIMS_TOKEN='test-secret-token-123456'")) {
		t.Fatalf("expected per-VM token in ISO config payload")
	}
	if !bytes.Contains(raw, []byte("http://10.0.2.2:19847")) {
		t.Fatalf("expected bridge URL in ISO config payload")
	}
	if !bytes.Contains(raw, []byte("Lemon-UNR Linux Guest Tools Agent")) {
		t.Fatalf("expected embedded python guest agent inside ISO")
	}
	if bytes.Contains(raw[25*isoSector:], []byte("\r\n")) {
		t.Fatalf("ISO scripts must use LF line endings, found CRLF")
	}
}
