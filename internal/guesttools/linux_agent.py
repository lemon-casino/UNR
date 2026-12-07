#!/usr/bin/env python3
"""Lemon-UNR Linux Guest Tools Agent.

Connects to the Lemon-UNR host HTTP + WebDAV bridge (http://10.0.2.2:<port>)
using the per-VM Bearer token stored in ~/.local/share/lemon-guest-tools/config.

Provides:
  - Live connection heartbeat (/v1/status)
  - Bidirectional host <-> guest clipboard sync (UTF-8 text, PNG images, copied files)
    supporting both Wayland (wl-clipboard) and X11 (xclip / xsel)
  - Host -> guest Unicode text injection (/v1/text-input)
  - Host -> guest drag-and-drop directly onto ~/Desktop (/v1/dnd/inbox)
  - Bidirectional shared folder sync between Windows <DataRoot>/shared/<vm> and ~/Lemon-Shared
"""

import base64
import hashlib
import io
import json
import os
import pathlib
import re
import shlex
import shutil
import signal
import socket
import struct
import subprocess
import sys
import tarfile
import threading
import time
import urllib.error
import urllib.parse
import urllib.request

AGENT_VERSION = 23
MAX_SYNC_BYTES = 256 * 1024 * 1024
APP_DIR = pathlib.Path.home() / ".local" / "share" / "lemon-guest-tools"
CONFIG_PATH = APP_DIR / "config"
SHARE_DIR = pathlib.Path.home() / "Lemon-Shared"
CLIP_STAGING_DIR = APP_DIR / "clipboard-files"
CLIP_WRITE_TMP = APP_DIR / ".clip-write.tmp"
GNOME_CLIP_BUS = "org.lemonunr.GuestClipboard"
GNOME_CLIP_PATH = "/org/lemonunr/GuestClipboard"


def log(msg: str) -> None:
    ts = time.strftime("%H:%M:%S")
    sys.stderr.write(f"[lemon-guest-agent {ts}] {msg}\n")
    sys.stderr.flush()


def load_config(path: pathlib.Path) -> dict:
    cfg = {}
    if not path.is_file():
        return cfg
    for raw in path.read_text(encoding="utf-8", errors="replace").splitlines():
        line = raw.strip()
        if not line or line.startswith("#") or "=" not in line:
            continue
        k, v = line.split("=", 1)
        k = k.strip()
        try:
            parts = shlex.split(v.strip())
            v = parts[0] if parts else ""
        except ValueError:
            v = v.strip().strip("'\"")
        cfg[k] = v
    return cfg


def text_hash(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def png_hash(data: bytes) -> str:
    return hashlib.sha256(b"png:" + data).hexdigest()


DATA_CONTROL_INTERFACES = ("zwlr_data_control_manager_v1", "ext_data_control_manager_v1")


def parse_wayland_globals_has_data_control(buf: bytes) -> tuple:
    """Parse buffered Wayland wire messages; return (done, has_data_control, consumed)."""
    off = 0
    total = len(buf)
    found = False
    while off + 8 <= total:
        obj_id, size_op = struct.unpack_from("<II", buf, off)
        msg_size = size_op >> 16
        opcode = size_op & 0xFFFF
        if msg_size < 8:
            return True, found, off
        if off + msg_size > total:
            break
        # wl_registry (id=2) :: global (opcode=0)
        if obj_id == 2 and opcode == 0 and msg_size >= 16:
            _name, str_len = struct.unpack_from("<II", buf, off + 8)
            if str_len > 0 and 16 + str_len <= msg_size:
                raw_iface = buf[off + 16 : off + 16 + str_len].rstrip(b"\x00")
                iface = raw_iface.decode("utf-8", "ignore")
                if iface in DATA_CONTROL_INTERFACES:
                    found = True
        # wl_callback (id=3) :: done (opcode=0)
        elif obj_id == 3 and opcode == 0:
            return True, found, off + msg_size
        off += msg_size
    return False, found, off


def wayland_has_data_control(sock_path: str) -> bool:
    """Query the Wayland compositor's registry without creating any window.

    Returns True only when the compositor advertises zwlr_data_control_manager_v1
    or ext_data_control_manager_v1 (KDE Plasma, Sway, Hyprland, wlroots, COSMIC).
    GNOME Mutter does not advertise either protocol, so calling wl-paste there
    spawns an xdg_toplevel popup (io.github.bugaevc.wl-clipboard) on every call.
    """
    if not sock_path or not hasattr(socket, "AF_UNIX"):
        return False
    s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
    try:
        s.settimeout(1.0)
        s.connect(sock_path)
        # wl_display(1).get_registry(opcode=1, new_id=2) + wl_display(1).sync(opcode=0, callback=3)
        req = struct.pack("<III", 1, (12 << 16) | 1, 2) + struct.pack("<III", 1, (12 << 16) | 0, 3)
        s.sendall(req)
        buf = bytearray()
        found = False
        deadline = time.monotonic() + 1.0
        while time.monotonic() < deadline:
            chunk = s.recv(4096)
            if not chunk:
                break
            buf.extend(chunk)
            done, chunk_found, consumed = parse_wayland_globals_has_data_control(bytes(buf))
            if chunk_found:
                found = True
            if consumed:
                del buf[:consumed]
            if done or found:
                break
        return found
    except Exception:
        return False
    finally:
        try:
            s.close()
        except Exception:
            pass


class GnomeClipboardClient:
    """Talks to the Lemon-UNR GNOME Shell extension over Session D-Bus.

    Prefers in-process PyGObject (gi.repository.Gio, preinstalled on Fedora and
    Ubuntu) for zero-overhead calls without argv limits, and falls back to gdbus.
    """

    def __init__(self) -> None:
        self._gio = None
        self._glib = None
        self._bus = None
        self._gio_checked = False

    def _ensure_gio(self):
        if self._gio_checked:
            return self._bus
        self._gio_checked = True
        try:
            import gi  # type: ignore

            gi.require_version("Gio", "2.0")
            gi.require_version("GLib", "2.0")
            from gi.repository import GLib, Gio  # type: ignore

            self._gio = Gio
            self._glib = GLib
            self._bus = Gio.bus_get_sync(Gio.BusType.SESSION, None)
        except Exception:
            self._bus = None
        return self._bus

    def ping(self):
        """Return uint32 clipboard serial if the GNOME extension is active, else None."""
        bus = self._ensure_gio()
        if bus is not None:
            try:
                res = bus.call_sync(
                    GNOME_CLIP_BUS,
                    GNOME_CLIP_PATH,
                    GNOME_CLIP_BUS,
                    "Ping",
                    None,
                    self._glib.VariantType.new("(u)"),
                    self._gio.DBusCallFlags.NO_AUTO_START,
                    1500,
                    None,
                )
                return int(res.unpack()[0])
            except Exception:
                return None
        if not shutil.which("gdbus"):
            return None
        try:
            r = subprocess.run(
                [
                    "gdbus", "call", "--session",
                    "--dest", GNOME_CLIP_BUS,
                    "--object-path", GNOME_CLIP_PATH,
                    "--method", f"{GNOME_CLIP_BUS}.Ping",
                ],
                capture_output=True,
                timeout=2,
            )
            if r.returncode != 0:
                return None
            m = re.search(r"(\d+)", r.stdout.decode("utf-8", "ignore"))
            return int(m.group(1)) if m else None
        except Exception:
            return None

    def get_clipboard(self):
        """Return (mime, raw_bytes, serial) or ('', b'', None)."""
        bus = self._ensure_gio()
        if bus is not None:
            try:
                res = bus.call_sync(
                    GNOME_CLIP_BUS,
                    GNOME_CLIP_PATH,
                    GNOME_CLIP_BUS,
                    "GetClipboard",
                    None,
                    self._glib.VariantType.new("(ssu)"),
                    self._gio.DBusCallFlags.NO_AUTO_START,
                    3000,
                    None,
                )
                mime, b64, serial = res.unpack()
                if not mime or not b64:
                    return "", b"", int(serial)
                return str(mime), base64.b64decode(b64), int(serial)
            except Exception:
                return "", b"", None
        if not shutil.which("gdbus"):
            return "", b"", None
        try:
            r = subprocess.run(
                [
                    "gdbus", "call", "--session",
                    "--dest", GNOME_CLIP_BUS,
                    "--object-path", GNOME_CLIP_PATH,
                    "--method", f"{GNOME_CLIP_BUS}.GetClipboard",
                ],
                capture_output=True,
                timeout=3,
            )
            if r.returncode != 0:
                return "", b"", None
            txt = r.stdout.decode("utf-8", "ignore").strip()
            m = re.match(r"^\('([^']*)',\s*'([^']*)',\s*(?:uint32\s+)?(\d+)\)$", txt)
            if not m:
                return "", b"", None
            mime, b64, serial = m.group(1), m.group(2), int(m.group(3))
            if not mime or not b64:
                return "", b"", serial
            return mime, base64.b64decode(b64), serial
        except Exception:
            return "", b"", None

    def set_clipboard(self, mime: str, data: bytes):
        """Write clipboard via GNOME Shell extension. Return (ok, serial)."""
        bus = self._ensure_gio()
        if bus is not None:
            try:
                b64 = base64.b64encode(data).decode("ascii")
                res = bus.call_sync(
                    GNOME_CLIP_BUS,
                    GNOME_CLIP_PATH,
                    GNOME_CLIP_BUS,
                    "SetClipboard",
                    self._glib.Variant("(ss)", (mime, b64)),
                    self._glib.VariantType.new("(bu)"),
                    self._gio.DBusCallFlags.NO_AUTO_START,
                    3000,
                    None,
                )
                ok, serial = res.unpack()
                return bool(ok), int(serial)
            except Exception:
                return False, None
        if not shutil.which("gdbus"):
            return False, None
        try:
            APP_DIR.mkdir(parents=True, exist_ok=True)
            CLIP_WRITE_TMP.write_bytes(data)
            try:
                os.chmod(CLIP_WRITE_TMP, 0o600)
            except OSError:
                pass
            r = subprocess.run(
                [
                    "gdbus", "call", "--session",
                    "--dest", GNOME_CLIP_BUS,
                    "--object-path", GNOME_CLIP_PATH,
                    "--method", f"{GNOME_CLIP_BUS}.SetClipboardFile",
                    mime,
                    str(CLIP_WRITE_TMP),
                ],
                capture_output=True,
                timeout=3,
            )
            if r.returncode != 0:
                return False, None
            txt = r.stdout.decode("utf-8", "ignore").strip()
            m = re.search(r"\((true|false),\s*(?:uint32\s+)?(\d+)\)", txt)
            if not m:
                return False, None
            return m.group(1) == "true", int(m.group(2))
        except Exception:
            return False, None


class ClipboardBackend:
    """Zero-popup clipboard backend across GNOME Wayland, wlroots/KDE Wayland, and X11.

    Modes:
      - gnome-dbus:          GNOME Shell extension via Session D-Bus (zero popups, full 2-way)
      - wayland-datacontrol: wl-copy/wl-paste on compositors with wlr/ext-data-control (zero popups)
      - xclip / xsel:        Pure X11 sessions (zero popups)
      - wayland-nopoll:      GNOME Wayland before extension loads: never polls wl-paste (zero Dock
                             flicker); still supports on-demand host->guest wl-copy until re-login.
    """

    def __init__(self) -> None:
        self._lock = threading.Lock()
        self._gnome = GnomeClipboardClient()
        self._gnome_active = False
        self._gnome_checked_at = 0.0
        self._gnome_last_serial = None
        self._wl_dc_cache = {}
        self._logged_nopoll = False
        self._logged_mode = ""

    def _wayland_socket(self) -> str:
        xdg = os.environ.get("XDG_RUNTIME_DIR") or f"/run/user/{os.getuid()}"
        disp = os.environ.get("WAYLAND_DISPLAY")
        if disp:
            p = pathlib.Path(disp) if os.path.isabs(disp) else pathlib.Path(xdg) / disp
            if p.exists():
                return str(p)
        for name in ("wayland-0", "wayland-1"):
            p = pathlib.Path(xdg) / name
            if p.exists():
                os.environ.setdefault("WAYLAND_DISPLAY", name)
                os.environ.setdefault("XDG_RUNTIME_DIR", xdg)
                return str(p)
        return ""

    def _has_wayland_data_control(self, sock_path: str) -> bool:
        if sock_path not in self._wl_dc_cache:
            self._wl_dc_cache[sock_path] = wayland_has_data_control(sock_path)
        return self._wl_dc_cache[sock_path]

    def _probe_gnome_dbus(self, force: bool = False) -> bool:
        now = time.monotonic()
        interval = 0.0 if force else (0.0 if self._gnome_active else 5.0)
        if not force and not self._gnome_active and (now - self._gnome_checked_at) < interval:
            return False
        self._gnome_checked_at = now
        serial = self._gnome.ping()
        if serial is not None:
            if not self._gnome_active:
                log("clipboard: using native GNOME Shell D-Bus bridge (zero popups)")
            self._gnome_active = True
            return True
        if self._gnome_active:
            self._gnome_active = False
            self._gnome_last_serial = None
        return False

    def _mode(self) -> str:
        if self._probe_gnome_dbus():
            mode = "gnome-dbus"
        else:
            wl_sock = self._wayland_socket()
            if wl_sock and shutil.which("wl-copy") and shutil.which("wl-paste"):
                if self._has_wayland_data_control(wl_sock):
                    mode = "wayland-datacontrol"
                else:
                    mode = "wayland-nopoll"
                    if not self._logged_nopoll:
                        self._logged_nopoll = True
                        log(
                            "clipboard: Wayland compositor lacks data-control protocol (GNOME Mutter); "
                            "disabling wl-paste polling to prevent Dock popups. "
                            "Log out and back in once to activate lemon-clipboard GNOME extension."
                        )
            elif not wl_sock and os.environ.get("DISPLAY"):
                if shutil.which("xclip"):
                    mode = "xclip"
                elif shutil.which("xsel"):
                    mode = "xsel"
                else:
                    mode = "none"
            elif not wl_sock and shutil.which("xclip"):
                os.environ.setdefault("DISPLAY", ":0")
                mode = "xclip"
            else:
                mode = "none"

        if mode != self._logged_mode and mode not in ("none", "wayland-nopoll"):
            self._logged_mode = mode
            if mode != "gnome-dbus":
                log(f"clipboard: active backend = {mode}")
        return mode

    def available(self) -> bool:
        return self._mode() != "none"

    def can_poll_read(self) -> bool:
        return self._mode() in ("gnome-dbus", "wayland-datacontrol", "xclip", "xsel")

    def list_types(self, mode: str) -> list:
        try:
            if mode == "wayland-datacontrol":
                r = subprocess.run(["wl-paste", "--list-types"], capture_output=True, timeout=2)
                if r.returncode == 0:
                    return [x.strip() for x in r.stdout.decode("utf-8", "ignore").splitlines() if x.strip()]
            elif mode == "xclip":
                r = subprocess.run(["xclip", "-selection", "clipboard", "-t", "TARGETS", "-o"], capture_output=True, timeout=2)
                if r.returncode == 0:
                    return [x.strip() for x in r.stdout.decode("utf-8", "ignore").splitlines() if x.strip()]
        except Exception:
            pass
        return []

    def read(self):
        """Return (kind, bytes) where kind is 'text', 'png', or ''.

        Never invokes wl-paste when on GNOME Wayland without data-control.
        """
        mode = self._mode()
        if mode in ("none", "wayland-nopoll"):
            return "", b""
        if mode == "gnome-dbus":
            serial = self._gnome.ping()
            if serial is None:
                self._gnome_active = False
                self._gnome_last_serial = None
                return "", b""
            if self._gnome_last_serial is not None and serial == self._gnome_last_serial:
                return "", b""
            mime, raw, read_serial = self._gnome.get_clipboard()
            if read_serial is not None:
                self._gnome_last_serial = read_serial
            if not mime or not raw:
                return "", b""
            if mime == "image/png" and raw.startswith(b"\x89PNG"):
                return "png", raw
            if mime.startswith("text/"):
                return "text", raw
            return "", b""

        types = set(self.list_types(mode))
        try:
            if "image/png" in types and not any(t.startswith("text/plain") or t == "UTF8_STRING" for t in types):
                if mode == "wayland-datacontrol":
                    r = subprocess.run(["wl-paste", "--no-newline", "--type", "image/png"], capture_output=True, timeout=3)
                    if r.returncode == 0 and r.stdout.startswith(b"\x89PNG"):
                        return "png", r.stdout
                elif mode == "xclip":
                    r = subprocess.run(["xclip", "-selection", "clipboard", "-t", "image/png", "-o"], capture_output=True, timeout=3)
                    if r.returncode == 0 and r.stdout.startswith(b"\x89PNG"):
                        return "png", r.stdout
            if mode == "wayland-datacontrol":
                r = subprocess.run(["wl-paste", "--no-newline", "--type", "text/plain;charset=utf-8"], capture_output=True, timeout=2)
                if r.returncode != 0:
                    r = subprocess.run(["wl-paste", "--no-newline"], capture_output=True, timeout=2)
                if r.returncode == 0 and r.stdout:
                    return "text", r.stdout
            elif mode == "xclip":
                r = subprocess.run(["xclip", "-selection", "clipboard", "-o"], capture_output=True, timeout=2)
                if r.returncode == 0 and r.stdout:
                    return "text", r.stdout
            elif mode == "xsel":
                r = subprocess.run(["xsel", "--clipboard", "--output"], capture_output=True, timeout=2)
                if r.returncode == 0 and r.stdout:
                    return "text", r.stdout
        except Exception:
            pass
        return "", b""

    def write(self, mime_type: str, data: bytes) -> bool:
        mode = self._mode()
        if mode == "none":
            return False
        with self._lock:
            try:
                if mode == "gnome-dbus":
                    ok, serial = self._gnome.set_clipboard(mime_type, data)
                    if serial is not None:
                        self._gnome_last_serial = serial
                    if ok:
                        return True
                    self._gnome_active = False
                    return False
                if mode in ("wayland-datacontrol", "wayland-nopoll"):
                    cmd = ["wl-copy", "--type", mime_type]
                    p = subprocess.Popen(cmd, stdin=subprocess.PIPE, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
                    assert p.stdin is not None
                    p.stdin.write(data)
                    p.stdin.close()
                    try:
                        p.wait(timeout=2)
                    except subprocess.TimeoutExpired:
                        pass
                    return True
                if mode == "xclip":
                    t = mime_type.split(";")[0].strip()
                    if t == "text/plain":
                        cmd = ["xclip", "-selection", "clipboard", "-i"]
                    else:
                        cmd = ["xclip", "-selection", "clipboard", "-t", t, "-i"]
                    r = subprocess.run(cmd, input=data, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=3)
                    return r.returncode == 0
                if mode == "xsel" and mime_type.startswith("text/"):
                    r = subprocess.run(["xsel", "--clipboard", "--input"], input=data, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=3)
                    return r.returncode == 0
            except Exception as e:
                log(f"clipboard write failed ({mode}): {e}")
        return False


class BridgeClient:
    def __init__(self, base_url: str, token: str) -> None:
        self.base_url = base_url.rstrip("/")
        self.token = token

    def request(self, method: str, path: str, body: bytes = None, headers: dict = None, timeout: float = 20.0):
        hdrs = {"Authorization": f"Bearer {self.token}"}
        if headers:
            hdrs.update(headers)
        req = urllib.request.Request(self.base_url + path, data=body, headers=hdrs, method=method)
        return urllib.request.urlopen(req, timeout=timeout)


def safe_extract_tar(stream: io.BufferedIOBase, dest_dir: pathlib.Path, unique_top: bool = False) -> list:
    dest_dir.mkdir(parents=True, exist_ok=True)
    dest_resolved = dest_dir.resolve()
    top_map = {}
    extracted_tops = []
    with tarfile.open(fileobj=stream, mode="r|*") as tf:
        for member in tf:
            raw_name = member.name.lstrip("/")
            parts = [p for p in pathlib.PurePosixPath(raw_name).parts if p not in ("", ".")]
            if not parts or any(p == ".." for p in parts):
                continue
            top = parts[0]
            if unique_top:
                if top not in top_map:
                    cand = top
                    if (dest_dir / cand).exists():
                        stem = pathlib.Path(top).stem if not member.isdir() else top
                        ext = pathlib.Path(top).suffix if not member.isdir() else ""
                        idx = 2
                        while (dest_dir / f"{stem} ({idx}){ext}").exists():
                            idx += 1
                        cand = f"{stem} ({idx}){ext}"
                    top_map[top] = cand
                    extracted_tops.append(dest_dir / cand)
                parts[0] = top_map[top]
            else:
                if top not in top_map:
                    top_map[top] = top
                    extracted_tops.append(dest_dir / top)
            target = (dest_dir / pathlib.Path(*parts)).resolve()
            try:
                target.relative_to(dest_resolved)
            except ValueError:
                continue
            if member.isdir():
                target.mkdir(parents=True, exist_ok=True)
            elif member.isfile():
                target.parent.mkdir(parents=True, exist_ok=True)
                src = tf.extractfile(member)
                if src is not None:
                    tmp = target.with_name(target.name + ".lemon.tmp")
                    with open(tmp, "wb") as out:
                        shutil.copyfileobj(src, out, 65536)
                    os.replace(tmp, target)
                    if member.mode & 0o111:
                        try:
                            os.chmod(target, 0o755)
                        except OSError:
                            pass
    return extracted_tops


class GuestAgent:
    def __init__(self, base_url: str, token: str, vm_name: str) -> None:
        self.client = BridgeClient(base_url, token)
        self.vm_name = vm_name
        self.clip = ClipboardBackend()
        self.stop_event = threading.Event()
        self.clip_lock = threading.Lock()
        self.last_clip_hash = ""
        self.last_clip_applied_at = 0.0
        self.known_remote_files = {}

    def heartbeat_loop(self) -> None:
        while not self.stop_event.is_set():
            try:
                payload = json.dumps({
                    "agent_version": AGENT_VERSION,
                    "mount_mode": "sync",
                }).encode("utf-8")
                with self.client.request(
                    "POST",
                    "/v1/status",
                    body=payload,
                    headers={"Content-Type": "application/json"},
                    timeout=5.0,
                ):
                    pass
            except Exception:
                pass
            self.stop_event.wait(5.0)

    def clipboard_h2g_loop(self) -> None:
        since = ""
        while not self.stop_event.is_set():
            if not self.clip.available():
                self.stop_event.wait(3.0)
                continue
            try:
                q = urllib.parse.urlencode({"since": since, "wait": "15", "accept": "image,files"})
                with self.client.request("GET", f"/v1/clipboard?{q}", timeout=22.0) as resp:
                    if resp.status == 204:
                        continue
                    kind = (resp.headers.get("X-Clip-Kind") or "text").lower()
                    h = resp.headers.get("X-Clip-Hash") or ""
                    body = resp.read()
                    if h:
                        since = h
                    if kind == "text":
                        norm = body.replace(b"\r\n", b"\n")
                        calc = h or text_hash(norm)
                        with self.clip_lock:
                            if calc == self.last_clip_hash:
                                continue
                            self.last_clip_hash = calc
                            self.last_clip_applied_at = time.monotonic()
                        self.clip.write("text/plain;charset=utf-8", norm)
                    elif kind == "png" and body.startswith(b"\x89PNG"):
                        calc = h or png_hash(body)
                        with self.clip_lock:
                            if calc == self.last_clip_hash:
                                continue
                            self.last_clip_hash = calc
                            self.last_clip_applied_at = time.monotonic()
                        self.clip.write("image/png", body)
                    elif kind == "files":
                        try:
                            meta = json.loads(body.decode("utf-8"))
                            drop_id = str(meta.get("drop_id") or "clip")
                        except Exception:
                            drop_id = "clip"
                        dest = CLIP_STAGING_DIR / drop_id
                        if dest.exists():
                            shutil.rmtree(dest, ignore_errors=True)
                        with self.client.request("GET", "/v1/clipboard?format=tar", timeout=60.0) as tar_resp:
                            tops = safe_extract_tar(tar_resp, dest, unique_top=False)
                        if tops:
                            uris = "\r\n".join(p.resolve().as_uri() for p in tops) + "\r\n"
                            with self.clip_lock:
                                self.last_clip_hash = h or text_hash(uris.encode("utf-8"))
                                self.last_clip_applied_at = time.monotonic()
                            self.clip.write("text/uri-list", uris.encode("utf-8"))
            except urllib.error.HTTPError as e:
                if e.code != 204:
                    self.stop_event.wait(2.0)
            except Exception:
                self.stop_event.wait(2.0)

    def clipboard_g2h_loop(self) -> None:
        while not self.stop_event.is_set():
            self.stop_event.wait(0.5)
            if not self.clip.can_poll_read():
                self.stop_event.wait(2.0)
                continue
            with self.clip_lock:
                if time.monotonic() - self.last_clip_applied_at < 0.7:
                    continue
            kind, data = self.clip.read()
            if not kind or not data:
                continue
            if kind == "text":
                data = data.replace(b"\r\n", b"\n")
                h = text_hash(data)
                ctype = "text/plain; charset=utf-8"
            elif kind == "png":
                h = png_hash(data)
                ctype = "image/png"
            else:
                continue
            with self.clip_lock:
                if h == self.last_clip_hash:
                    continue
            try:
                with self.client.request(
                    "POST",
                    "/v1/clipboard",
                    body=data,
                    headers={"Content-Type": ctype},
                    timeout=6.0,
                ) as resp:
                    ret_hash = resp.headers.get("X-Clip-Hash") or h
                    with self.clip_lock:
                        self.last_clip_hash = ret_hash
                        self.last_clip_applied_at = time.monotonic()
            except Exception:
                pass

    def text_input_loop(self) -> None:
        while not self.stop_event.is_set():
            try:
                with self.client.request("GET", "/v1/text-input?wait=15", timeout=22.0) as resp:
                    if resp.status == 204:
                        continue
                    input_id = resp.headers.get("X-Input-Id") or ""
                    body = resp.read()
                    if not input_id:
                        continue
                    ok = False
                    if body and self.clip.available():
                        norm = body.replace(b"\r\n", b"\n")
                        with self.clip_lock:
                            self.last_clip_hash = text_hash(norm)
                            self.last_clip_applied_at = time.monotonic()
                        ok = self.clip.write("text/plain;charset=utf-8", norm)
                    ack_q = urllib.parse.urlencode({"id": input_id, "status": "ok" if ok else "err"})
                    with self.client.request("POST", f"/v1/text-input/ack?{ack_q}", body=b"", timeout=5.0):
                        pass
            except urllib.error.HTTPError as e:
                if e.code != 204:
                    self.stop_event.wait(2.0)
            except Exception:
                self.stop_event.wait(2.0)

    def dnd_inbox_loop(self) -> None:
        desktop = pathlib.Path.home() / "Desktop"
        while not self.stop_event.is_set():
            try:
                with self.client.request("GET", "/v1/dnd/inbox?wait=15", timeout=22.0) as resp:
                    if resp.status == 204:
                        continue
                    drop_id = resp.headers.get("X-Drop-Id") or ""
                    resp.read()
                    if not drop_id:
                        continue
                    target_dir = desktop if desktop.is_dir() else SHARE_DIR
                    status = "ok"
                    try:
                        q = urllib.parse.urlencode({"id": drop_id})
                        with self.client.request("GET", f"/v1/dnd/inbox/archive?{q}", timeout=180.0) as tar_resp:
                            safe_extract_tar(tar_resp, target_dir, unique_top=True)
                    except Exception as e:
                        log(f"DnD extract failed ({drop_id}): {e}")
                        status = "extract_error"
                    ack_q = urllib.parse.urlencode({"id": drop_id, "status": status})
                    try:
                        with self.client.request("POST", f"/v1/dnd/inbox/ack?{ack_q}", body=b"", timeout=10.0):
                            pass
                    except Exception:
                        pass
            except urllib.error.HTTPError as e:
                if e.code != 204:
                    self.stop_event.wait(2.0)
            except Exception:
                self.stop_event.wait(2.0)

    def file_sync_loop(self) -> None:
        SHARE_DIR.mkdir(parents=True, exist_ok=True)
        while not self.stop_event.is_set():
            try:
                self._sync_shared_once()
            except Exception:
                pass
            self.stop_event.wait(2.5)

    def _sync_shared_once(self) -> None:
        SHARE_DIR.mkdir(parents=True, exist_ok=True)
        remote = {}
        with self.client.request("GET", "/v1/files", timeout=8.0) as resp:
            text = resp.read().decode("utf-8", "replace")
        for line in text.splitlines():
            parts = line.split("\t")
            if len(parts) < 3:
                continue
            try:
                mtime = int(parts[0])
                size = int(parts[1])
            except ValueError:
                continue
            rel = parts[2].strip()
            if not rel or rel.startswith(".") or ".." in pathlib.PurePosixPath(rel).parts:
                continue
            remote[rel] = (mtime, size)

        local = {}
        for root, dirs, files in os.walk(SHARE_DIR):
            dirs[:] = [d for d in dirs if not d.startswith(".")]
            for fn in files:
                if fn.startswith(".") or fn.endswith(".lemon.tmp"):
                    continue
                full = pathlib.Path(root) / fn
                if full.is_symlink():
                    continue
                try:
                    st = full.stat()
                except OSError:
                    continue
                if st.st_size > MAX_SYNC_BYTES:
                    continue
                rel = full.relative_to(SHARE_DIR).as_posix()
                local[rel] = (int(st.st_mtime), st.st_size)

        # Download new or newer host files into ~/Lemon-Shared.
        for rel, (r_mtime, r_size) in remote.items():
            l_info = local.get(rel)
            need_dl = False
            if l_info is None:
                # Only download if it wasn't just deleted locally after a prior sync,
                # or if remote changed since we last saw it.
                if self.known_remote_files.get(rel) != (r_mtime, r_size):
                    need_dl = True
            else:
                l_mtime, l_size = l_info
                if r_mtime > l_mtime + 2 or (r_size != l_size and r_mtime >= l_mtime):
                    need_dl = True
            if need_dl:
                q = urllib.parse.urlencode({"path": rel})
                dst = SHARE_DIR / pathlib.Path(*rel.split("/"))
                dst.parent.mkdir(parents=True, exist_ok=True)
                tmp = dst.with_name(dst.name + ".lemon.tmp")
                try:
                    with self.client.request("GET", f"/v1/file?{q}", timeout=60.0) as resp, open(tmp, "wb") as out:
                        shutil.copyfileobj(resp, out, 65536)
                    os.utime(tmp, (r_mtime, r_mtime))
                    os.replace(tmp, dst)
                    local[rel] = (r_mtime, r_size)
                except Exception:
                    try:
                        tmp.unlink(missing_ok=True)
                    except OSError:
                        pass

        # Upload new or newer local guest files back to Windows shared/<vm>.
        for rel, (l_mtime, l_size) in local.items():
            r_info = remote.get(rel)
            need_ul = False
            if r_info is None:
                need_ul = True
            else:
                r_mtime, r_size = r_info
                if l_mtime > r_mtime + 2:
                    need_ul = True
            if need_ul:
                src = SHARE_DIR / pathlib.Path(*rel.split("/"))
                q = urllib.parse.urlencode({"path": rel})
                try:
                    data = src.read_bytes()
                    with self.client.request(
                        "PUT",
                        f"/v1/file?{q}",
                        body=data,
                        headers={"Content-Type": "application/octet-stream"},
                        timeout=60.0,
                    ):
                        pass
                    remote[rel] = (l_mtime, l_size)
                except Exception:
                    pass

        self.known_remote_files = remote

    def run(self) -> None:
        log(f"starting for VM={self.vm_name} host={self.client.base_url} clipboard={self.clip._mode()}")
        threads = [
            threading.Thread(target=self.heartbeat_loop, name="heartbeat", daemon=True),
            threading.Thread(target=self.clipboard_h2g_loop, name="clip-h2g", daemon=True),
            threading.Thread(target=self.clipboard_g2h_loop, name="clip-g2h", daemon=True),
            threading.Thread(target=self.text_input_loop, name="text-input", daemon=True),
            threading.Thread(target=self.dnd_inbox_loop, name="dnd-inbox", daemon=True),
            threading.Thread(target=self.file_sync_loop, name="file-sync", daemon=True),
        ]
        for th in threads:
            th.start()
        while not self.stop_event.is_set():
            self.stop_event.wait(1.0)


def main() -> int:
    cfg = load_config(CONFIG_PATH)
    host_url = cfg.get("REIMS_HOST_URL", "")
    token = cfg.get("REIMS_TOKEN", "")
    vm_name = cfg.get("REIMS_VM", "linux")
    if not host_url or not token:
        log(f"missing REIMS_HOST_URL or REIMS_TOKEN in {CONFIG_PATH}")
        return 1
    agent = GuestAgent(host_url, token, vm_name)

    def _stop(_sig, _frame):
        agent.stop_event.set()

    signal.signal(signal.SIGTERM, _stop)
    signal.signal(signal.SIGINT, _stop)
    agent.run()
    return 0


if __name__ == "__main__":
    sys.exit(main())
