package guesttools

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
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
	if !bytes.Contains(raw, []byte("org.lemonunr.GuestClipboard")) {
		t.Fatalf("expected embedded GNOME Wayland clipboard extension inside ISO")
	}
	if !bytes.Contains(raw, []byte("zwlr_data_control_manager_v1")) {
		t.Fatalf("expected Wayland data-control registry probe inside linux_agent.py")
	}
	if !bytes.Contains(raw, []byte("90-lemon-host-dns.conf")) {
		t.Fatalf("expected Host DNS helper scripts inside ISO")
	}
	if !bytes.Contains(raw, []byte("AGENT_VERSION = "+strconv.Itoa(CurrentLinuxAgentVersion))) {
		t.Fatalf("expected embedded linux_agent.py to declare AGENT_VERSION = %d", CurrentLinuxAgentVersion)
	}
	if bytes.Contains(raw[25*isoSector:], []byte("\r\n")) {
		t.Fatalf("ISO scripts must use LF line endings, found CRLF")
	}
}

func findPython3() string {
	for _, cand := range []string{"python3", "python"} {
		p, err := exec.LookPath(cand)
		if err != nil {
			continue
		}
		if exec.Command(p, "-c", "import sys; sys.exit(0 if sys.version_info >= (3, 8) else 1)").Run() == nil {
			return p
		}
	}
	return ""
}

func TestLinuxAgentClipboardModeAndWaylandWireParser(t *testing.T) {
	py := findPython3()
	if py == "" {
		t.Skip("python3 not installed on test host")
	}
	script := `
import importlib.util, pathlib, struct, sys

spec = importlib.util.spec_from_file_location("linux_agent", sys.argv[1])
mod = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mod)

def wl_global(name_id, iface, version=1):
    raw = iface.encode("utf-8") + b"\x00"
    pad = (-len(raw)) % 4
    body = struct.pack("<II", name_id, len(raw)) + raw + (b"\x00" * pad) + struct.pack("<I", version)
    size = 8 + len(body)
    return struct.pack("<II", 2, (size << 16) | 0) + body

def wl_done(cb_id=3):
    return struct.pack("<III", cb_id, (12 << 16) | 0, 0)

gnome_stream = wl_global(1, "wl_compositor") + wl_global(2, "wl_data_device_manager") + wl_global(3, "xdg_wm_base") + wl_done()
done, has_dc, consumed = mod.parse_wayland_globals_has_data_control(gnome_stream)
assert done and not has_dc and consumed == len(gnome_stream), (done, has_dc, consumed)

wlr_stream = wl_global(1, "wl_compositor") + wl_global(2, "zwlr_data_control_manager_v1") + wl_done()
done, has_dc, consumed = mod.parse_wayland_globals_has_data_control(wlr_stream)
assert done and has_dc, (done, has_dc)

ext_stream = wl_global(1, "ext_data_control_manager_v1") + wl_done()
done, has_dc, consumed = mod.parse_wayland_globals_has_data_control(ext_stream)
assert done and has_dc, (done, has_dc)

# Fragmented packet must wait cleanly without crashing.
done, has_dc, consumed = mod.parse_wayland_globals_has_data_control(ext_stream[:10])
assert not done and not has_dc and consumed == 0, (done, has_dc, consumed)

# GNOME Wayland without extension & without data-control must select wayland-nopoll and never invoke wl-paste.
cb = mod.ClipboardBackend()
cb._gnome.ping = lambda: None
cb._wayland_socket = lambda: "/run/user/1000/wayland-0"
cb._has_wayland_data_control = lambda _p: False
orig_which = mod.shutil.which
orig_run = mod.subprocess.run
mod.shutil.which = lambda name: "/usr/bin/" + name if name in ("wl-copy", "wl-paste") else None
called = []
mod.subprocess.run = lambda *a, **kw: called.append(a)
try:
    assert cb._mode() == "wayland-nopoll", cb._mode()
    assert not cb.can_poll_read()
    assert cb.read() == ("", b"")
    assert not called, f"wl-paste must not be called in wayland-nopoll mode: {called}"

    # When GNOME D-Bus extension becomes available, upgrade to gnome-dbus and gate reads on serial.
    serial = [10]
    reads = [0]
    cb._gnome.ping = lambda: serial[0]
    def fake_get():
        reads[0] += 1
        return ("text/plain;charset=utf-8", b"hello-gnome", serial[0])
    cb._gnome.get_clipboard = fake_get
    cb._gnome_checked_at = 0.0
    assert cb._mode() == "gnome-dbus", cb._mode()
    assert cb.can_poll_read()
    assert cb.read() == ("text", b"hello-gnome")
    assert cb.read() == ("", b"")
    assert reads[0] == 1, f"unchanged serial should skip GetClipboard, got {reads[0]}"
    serial[0] = 11
    assert cb.read() == ("text", b"hello-gnome")
    assert reads[0] == 2
finally:
    mod.shutil.which = orig_which
    mod.subprocess.run = orig_run

# Verify Nautilus folder matching (gtkPath, numeric ID, title) and drag-out tar builder.
win_map = {
    "/org/gnome/Nautilus/window/1": ["/tmp/work"],
    "/org/gnome/Nautilus/window/2": ["/tmp/downloads"],
}
assert str(mod.match_nautilus_dir(win_map, "/org/gnome/Nautilus/window/2", "Downloads")).replace("\\", "/") == "/tmp/downloads"
assert str(mod.match_nautilus_dir({"2": ["/tmp/downloads"]}, "/org/gnome/Nautilus/window/2", "")).replace("\\", "/") == "/tmp/downloads"
assert str(mod.match_nautilus_dir({"*": ["/tmp/work", "/tmp/downloads"]}, "", "downloads")).replace("\\", "/") == "/tmp/downloads"

import tempfile, tarfile
with tempfile.TemporaryDirectory() as td:
    p1 = pathlib.Path(td) / "a.txt"
    p1.write_text("hello", encoding="utf-8")
    sub = pathlib.Path(td) / "dir1"
    sub.mkdir()
    (sub / "b.txt").write_text("world", encoding="utf-8")
    out_tar = pathlib.Path(td) / "out.tar"
    cnt = mod.build_drag_out_tar([str(p1), str(sub)], out_tar)
    assert cnt == 2, cnt
    with tarfile.open(out_tar, "r") as tf:
        names = tf.getnames()
        assert "a.txt" in names and "dir1/b.txt" in names, names

    # Verify folder list parser, GTK bookmark sync (preserving user bookmarks), and proxy.env writer.
    folders = mod.parse_folders_list("proj-1|rw|2|Projects\nlogs-2|ro|1|Logs\n")
    assert len(folders) == 2 and folders[0]["id"] == "proj-1" and folders[1]["mode"] == "ro", folders

    bm = pathlib.Path(td) / "bookmarks"
    bm.write_text("file:///home/u/Keep Keep\ndav://old/ Old [Lemon-UNR]\n", encoding="utf-8")
    assert mod.sync_gtk_bookmarks(bm, [("dav://reims@10.0.2.2:19847/dav/linux/", "Lemon-Shared")])
    bm_txt = bm.read_text(encoding="utf-8")
    assert "file:///home/u/Keep Keep" in bm_txt
    assert "dav://old/" not in bm_txt
    assert "dav://reims@10.0.2.2:19847/dav/linux/ Lemon-Shared [Lemon-UNR]" in bm_txt

    penv = pathlib.Path(td) / "proxy.env"
    mod.write_proxy_env(penv, "http://10.0.2.2:19901")
    assert "export http_proxy=http://10.0.2.2:19901" in penv.read_text(encoding="utf-8")
    mod.write_proxy_env(penv, "")
    assert "unset http_proxy" in penv.read_text(encoding="utf-8")

    # Verify HostDNSForwarder live UDP -> HTTP /v1/dns-query round-trip.
    import http.server, socket, threading
    class DNSHandler(http.server.BaseHTTPRequestHandler):
        def do_POST(self):
            ln = int(self.headers.get("Content-Length", "0"))
            body = self.rfile.read(ln)
            self.send_response(200)
            self.send_header("Content-Type", "application/dns-message")
            self.end_headers()
            self.wfile.write(b"RESP:" + body)
        def log_message(self, *args):
            pass
    srv = http.server.HTTPServer(("127.0.0.1", 0), DNSHandler)
    th = threading.Thread(target=srv.serve_forever, daemon=True)
    th.start()
    try:
        client = mod.BridgeClient(f"http://127.0.0.1:{srv.server_port}", "tok123")
        fwd = mod.HostDNSForwarder(client, listen_port=0, dropin_path=pathlib.Path(td) / "dns.conf")
        fwd.set_enabled(True)
        assert fwd.bound_port > 0
        s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        s.settimeout(3.0)
        s.sendto(b"Q1234", ("127.0.0.1", fwd.bound_port))
        reply, _ = s.recvfrom(1024)
        s.close()
        assert reply == b"RESP:Q1234", reply
        assert fwd.status(True) == (False, False)
        (pathlib.Path(td) / "dns.conf").write_text("[Resolve]\n", encoding="utf-8")
        assert fwd.status(True) == (True, False)
        fwd.set_enabled(False)
        assert fwd.status(False) == (False, True)
    finally:
        srv.shutdown()
        srv.server_close()
`
	cmd := exec.Command(py, "-c", script, "linux_agent.py")
	cmd.Env = append(os.Environ(), "PYTHONDONTWRITEBYTECODE=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("python clipboard policy test failed: %v\n%s", err, string(out))
	}
}
