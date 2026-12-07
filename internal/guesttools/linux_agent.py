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
PROXY_ENV_PATH = APP_DIR / "proxy.env"
SHARE_DIR = pathlib.Path.home() / "Lemon-Shared"
CLIP_STAGING_DIR = APP_DIR / "clipboard-files"
CLIP_WRITE_TMP = APP_DIR / ".clip-write.tmp"
DND_OUT_TMP = APP_DIR / ".dnd-out.tar"
GTK_BOOKMARKS_PATH = pathlib.Path.home() / ".config" / "gtk-3.0" / "bookmarks"
BOOKMARK_TAG = " [Lemon-UNR]"
HOST_DNS_LISTEN_PORT = 15353
HOST_DNS_DROPIN_PATH = pathlib.Path("/etc/systemd/resolved.conf.d/90-lemon-host-dns.conf")
GNOME_CLIP_BUS = "org.lemonunr.GuestClipboard"
GNOME_CLIP_PATH = "/org/lemonunr/GuestClipboard"
TERMINAL_WM_CLASSES = (
    "ptyxis", "gnome-terminal", "kgx", "org.gnome.console",
    "konsole", "alacritty", "kitty", "wezterm",
    "xfce4-terminal", "foot", "tilix", "xterm", "terminator",
)
FILE_MANAGER_WM_CLASSES = (
    "nautilus", "files", "dolphin", "thunar", "nemo", "pcmanfm", "caja",
)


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

    def get_drag_files(self):
        """Return (serial_or_none, [local_paths], pending) from GNOME Shell SELECTION_DND."""
        bus = self._ensure_gio()
        if bus is not None:
            try:
                res = bus.call_sync(
                    GNOME_CLIP_BUS,
                    GNOME_CLIP_PATH,
                    GNOME_CLIP_BUS,
                    "GetDragFiles",
                    None,
                    self._glib.VariantType.new("(uasb)"),
                    self._gio.DBusCallFlags.NO_AUTO_START,
                    1500,
                    None,
                )
                serial, paths, pending = res.unpack()
                return int(serial), [str(p) for p in paths if p], bool(pending)
            except Exception:
                return None, [], False
        if not shutil.which("gdbus"):
            return None, [], False
        try:
            r = subprocess.run(
                [
                    "gdbus", "call", "--session",
                    "--dest", GNOME_CLIP_BUS,
                    "--object-path", GNOME_CLIP_PATH,
                    "--method", f"{GNOME_CLIP_BUS}.GetDragFiles",
                ],
                capture_output=True,
                timeout=2,
            )
            if r.returncode != 0:
                return None, [], False
            txt = r.stdout.decode("utf-8", "ignore").strip()
            m = re.match(r"^\((?:uint32\s+)?(\d+),\s*(?:@as\s+)?\[(.*)\],\s*(true|false)\)$", txt)
            if not m:
                return None, [], False
            serial = int(m.group(1))
            pending = m.group(3) == "true"
            paths = re.findall(r"'([^']*)'", m.group(2))
            return serial, [p for p in paths if p], pending
        except Exception:
            return None, [], False

    def resolve_drop_target(self, rx: float, ry: float):
        """Return (wm_class, title, gtk_path, pid, kind) for the window at (rx, ry)."""
        bus = self._ensure_gio()
        if bus is not None:
            try:
                res = bus.call_sync(
                    GNOME_CLIP_BUS,
                    GNOME_CLIP_PATH,
                    GNOME_CLIP_BUS,
                    "ResolveDropTarget",
                    self._glib.Variant("(dd)", (float(rx), float(ry))),
                    self._glib.VariantType.new("(sssus)"),
                    self._gio.DBusCallFlags.NO_AUTO_START,
                    1500,
                    None,
                )
                wm_cls, title, gtk_path, pid, kind = res.unpack()
                return str(wm_cls), str(title), str(gtk_path), int(pid), str(kind)
            except Exception:
                return "", "", "", 0, ""
        if not shutil.which("gdbus"):
            return "", "", "", 0, ""
        try:
            r = subprocess.run(
                [
                    "gdbus", "call", "--session",
                    "--dest", GNOME_CLIP_BUS,
                    "--object-path", GNOME_CLIP_PATH,
                    "--method", f"{GNOME_CLIP_BUS}.ResolveDropTarget",
                    f"{rx:.4f}", f"{ry:.4f}",
                ],
                capture_output=True,
                timeout=2,
            )
            if r.returncode != 0:
                return "", "", "", 0, ""
            txt = r.stdout.decode("utf-8", "ignore").strip()
            m = re.match(r"^\('([^']*)',\s*'([^']*)',\s*'([^']*)',\s*(?:uint32\s+)?(\d+),\s*'([^']*)'\)$", txt)
            if not m:
                return "", "", "", 0, ""
            return m.group(1), m.group(2), m.group(3), int(m.group(4)), m.group(5)
        except Exception:
            return "", "", "", 0, ""

    def query_nautilus_windows(self) -> dict:
        """Query Nautilus OpenWindowsWithLocations (fallback OpenLocations) via D-Bus.

        Returns {window_key: [local_dir_path, ...]}.
        """
        out = {}
        bus = self._ensure_gio()
        if bus is not None:
            for prop in ("OpenWindowsWithLocations", "OpenLocations"):
                try:
                    res = bus.call_sync(
                        "org.freedesktop.FileManager1",
                        "/org/freedesktop/FileManager1",
                        "org.freedesktop.DBus.Properties",
                        "Get",
                        self._glib.Variant("(ss)", ("org.freedesktop.FileManager1", prop)),
                        self._glib.VariantType.new("(v)"),
                        self._gio.DBusCallFlags.NO_AUTO_START,
                        1500,
                        None,
                    )
                    val = res.unpack()[0]
                    if isinstance(val, dict):
                        for k, uris in val.items():
                            dirs = [p for p in (uri_to_local_dir(u) for u in uris) if p]
                            if dirs:
                                out[str(k)] = dirs
                        if out:
                            return out
                    elif isinstance(val, (list, tuple)):
                        dirs = [p for p in (uri_to_local_dir(u) for u in val) if p]
                        if dirs:
                            return {"*": dirs}
                except Exception:
                    continue
            return out

        if not shutil.which("gdbus"):
            return out
        for prop in ("OpenWindowsWithLocations", "OpenLocations"):
            try:
                r = subprocess.run(
                    [
                        "gdbus", "call", "--session",
                        "--dest", "org.freedesktop.FileManager1",
                        "--object-path", "/org/freedesktop/FileManager1",
                        "--method", "org.freedesktop.DBus.Properties.Get",
                        "org.freedesktop.FileManager1", prop,
                    ],
                    capture_output=True,
                    timeout=2,
                )
                if r.returncode != 0:
                    continue
                txt = r.stdout.decode("utf-8", "ignore")
                uris = re.findall(r"file://[^'\"\s,\]]+", txt)
                dirs = [p for p in (uri_to_local_dir(u) for u in uris) if p]
                if dirs:
                    return {"*": dirs}
            except Exception:
                continue
        return out


def uri_to_local_dir(uri: str):
    if not uri or not uri.startswith("file://"):
        return None
    parsed = urllib.parse.urlparse(uri)
    if parsed.netloc and parsed.netloc not in ("", "localhost"):
        return None
    p = urllib.parse.unquote(parsed.path)
    if p and os.path.isdir(p) and os.access(p, os.W_OK):
        return p
    return None


def resolve_desktop_dir() -> pathlib.Path:
    """Resolve the user's localized Desktop directory (e.g. ~/桌面 or ~/Desktop)."""
    home = pathlib.Path.home()
    if shutil.which("xdg-user-dir"):
        try:
            r = subprocess.run(["xdg-user-dir", "DESKTOP"], capture_output=True, text=True, timeout=2)
            cand = r.stdout.strip()
            if r.returncode == 0 and cand and cand != str(home):
                p = pathlib.Path(cand)
                if p.is_dir():
                    return p
        except Exception:
            pass
    user_dirs = home / ".config" / "user-dirs.dirs"
    if user_dirs.is_file():
        try:
            for raw in user_dirs.read_text(encoding="utf-8", errors="ignore").splitlines():
                line = raw.strip()
                if line.startswith("XDG_DESKTOP_DIR="):
                    val = line.split("=", 1)[1].strip().strip('"').strip("'")
                    val = val.replace("$HOME", str(home))
                    p = pathlib.Path(val)
                    if p.is_dir() and p != home:
                        return p
        except Exception:
            pass
    for name in ("Desktop", "桌面"):
        p = home / name
        if p.is_dir():
            return p
    return SHARE_DIR


def match_nautilus_dir(win_map: dict, gtk_path: str, title: str):
    """Pick the best open Nautilus folder matching gtk_path / window title."""
    if not win_map:
        return None
    if gtk_path and gtk_path in win_map and win_map[gtk_path]:
        return pathlib.Path(win_map[gtk_path][0])
    if gtk_path:
        win_id = gtk_path.rstrip("/").rsplit("/", 1)[-1]
        for k, dirs in win_map.items():
            if not dirs:
                continue
            if k == win_id or k.rstrip("/").rsplit("/", 1)[-1] == win_id:
                return pathlib.Path(dirs[0])
    all_dirs = []
    for dirs in win_map.values():
        for d in dirs:
            if d not in all_dirs:
                all_dirs.append(d)
    if not all_dirs:
        return None
    low_title = (title or "").strip().lower()
    home_str = str(pathlib.Path.home())
    if low_title:
        for d in all_dirs:
            base = os.path.basename(d.rstrip("/")).lower()
            if base and (low_title == base or base in low_title):
                return pathlib.Path(d)
            if d == home_str and low_title in ("home", "主目录", "主文件夹", "files", "文件"):
                return pathlib.Path(d)
    return pathlib.Path(all_dirs[0])


def resolve_terminal_cwd(window_pid: int):
    """Find the active foreground shell's working directory under a terminal PID."""
    if window_pid <= 0 or not os.path.isdir("/proc"):
        return None
    children = {}
    try:
        for entry in os.listdir("/proc"):
            if not entry.isdigit():
                continue
            pid = int(entry)
            try:
                stat = pathlib.Path(f"/proc/{pid}/stat").read_text(encoding="utf-8", errors="ignore")
                rparen = stat.rfind(")")
                if rparen < 0:
                    continue
                fields = stat[rparen + 2 :].split()
                if len(fields) >= 2:
                    ppid = int(fields[1])
                    children.setdefault(ppid, []).append(pid)
            except OSError:
                continue
    except OSError:
        return None

    # BFS descendants of window_pid; inspect deepest/newest descendants first.
    desc = []
    queue = [window_pid]
    seen = {window_pid}
    while queue:
        cur = queue.pop(0)
        for ch in children.get(cur, ()):
            if ch not in seen:
                seen.add(ch)
                desc.append(ch)
                queue.append(ch)
    home_str = str(pathlib.Path.home())
    fallback_home = None
    for pid in reversed(desc):
        try:
            cwd = os.readlink(f"/proc/{pid}/cwd")
            if cwd and os.path.isdir(cwd) and os.access(cwd, os.W_OK):
                if cwd != home_str:
                    return pathlib.Path(cwd)
                fallback_home = pathlib.Path(cwd)
        except OSError:
            continue
    return fallback_home


def notify_desktop(summary: str, body: str) -> None:
    if not shutil.which("notify-send"):
        return
    try:
        subprocess.Popen(
            ["notify-send", "-a", "Lemon-UNR", "-t", "3500", summary, body],
            stdout=subprocess.DEVNULL,
            stderr=subprocess.DEVNULL,
        )
    except Exception:
        pass


def build_drag_out_tar(paths: list, out_path: pathlib.Path) -> int:
    """Pack existing local files/directories into a POSIX tar at out_path."""
    used = set()
    added = 0
    total_bytes = 0
    with tarfile.open(out_path, "w") as tf:
        for raw in paths:
            if not raw or raw == "/":
                continue
            p = pathlib.Path(raw)
            if not p.exists():
                continue
            base = p.name
            if not base or base in (".", ".."):
                continue
            arcname = base
            idx = 2
            while arcname.lower() in used:
                stem = p.stem if p.is_file() else base
                ext = p.suffix if p.is_file() else ""
                arcname = f"{stem} ({idx}){ext}"
                idx += 1
            used.add(arcname.lower())
            if p.is_file():
                sz = p.stat().st_size
                if total_bytes + sz > MAX_SYNC_BYTES:
                    continue
                total_bytes += sz
                tf.add(p, arcname=arcname, recursive=False)
                added += 1
            elif p.is_dir():
                tf.add(p, arcname=arcname, recursive=True)
                added += 1
    return added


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


def parse_folders_list(text: str) -> list:
    """Parse GET /v1/folders lines (`id|mode|generation|name`)."""
    out = []
    for raw in (text or "").splitlines():
        line = raw.strip()
        if not line or "|" not in line:
            continue
        parts = line.split("|", 3)
        if len(parts) < 4:
            continue
        fid, mode, gen, name = parts[0].strip(), parts[1].strip(), parts[2].strip(), parts[3].strip()
        if not fid:
            continue
        out.append({"id": fid, "mode": mode, "generation": gen, "name": name or fid})
    return out


def sync_gtk_bookmarks(bookmarks_path: pathlib.Path, entries: list) -> bool:
    """Replace only Lemon-UNR managed entries (ending in BOOKMARK_TAG) in GTK bookmarks."""
    try:
        existing = []
        if bookmarks_path.is_file():
            existing = bookmarks_path.read_text(encoding="utf-8", errors="replace").splitlines()
        kept = [ln for ln in existing if not ln.endswith(BOOKMARK_TAG)]
        managed = [f"{uri} {label}{BOOKMARK_TAG}" for uri, label in entries if uri and label]
        final_lines = kept + managed
        new_text = ("\n".join(final_lines) + "\n") if final_lines else ""
        old_text = ("\n".join(existing) + "\n") if existing else ""
        if new_text == old_text:
            return False
        bookmarks_path.parent.mkdir(parents=True, exist_ok=True)
        tmp = bookmarks_path.with_name(bookmarks_path.name + ".lemon.tmp")
        tmp.write_text(new_text, encoding="utf-8")
        os.replace(tmp, bookmarks_path)
        return True
    except Exception:
        return False


def write_proxy_env(env_path: pathlib.Path, proxy_url: str) -> None:
    """Atomically write shell proxy exports for host proxy sharing."""
    url = (proxy_url or "").strip()
    env_path.parent.mkdir(parents=True, exist_ok=True)
    if url:
        quoted = shlex.quote(url)
        body = (
            "# Managed by Lemon-UNR Linux Guest Tools\n"
            f"export http_proxy={quoted}\n"
            f"export https_proxy={quoted}\n"
            f"export HTTP_PROXY={quoted}\n"
            f"export HTTPS_PROXY={quoted}\n"
            "export no_proxy='localhost,127.0.0.1,10.0.2.2,.local'\n"
            "export NO_PROXY='localhost,127.0.0.1,10.0.2.2,.local'\n"
        )
    else:
        body = (
            "# Managed by Lemon-UNR Linux Guest Tools (disabled)\n"
            "unset http_proxy https_proxy HTTP_PROXY HTTPS_PROXY\n"
        )
    tmp = env_path.with_name(env_path.name + ".lemon.tmp")
    tmp.write_text(body, encoding="utf-8")
    os.replace(tmp, env_path)


class ProxySyncer:
    """Syncs host proxy URL to proxy.env and desktop proxy settings (GNOME/KDE)."""

    def __init__(self, env_path: pathlib.Path = PROXY_ENV_PATH) -> None:
        self.env_path = env_path
        self.last_url = None
        self._applied_desktop = False

    def apply(self, proxy_url: str) -> None:
        url = (proxy_url or "").strip()
        if url == self.last_url:
            return
        self.last_url = url
        try:
            write_proxy_env(self.env_path, url)
        except Exception as e:
            log(f"proxy.env write failed: {e}")
        self._apply_gnome(url)
        self._apply_kde(url)

    def _apply_gnome(self, url: str) -> None:
        if not shutil.which("gsettings"):
            return
        try:
            if url:
                parsed = urllib.parse.urlparse(url)
                host = parsed.hostname or ""
                port = parsed.port or 0
                if not host or port <= 0:
                    return
                subprocess.run(["gsettings", "set", "org.gnome.system.proxy.http", "host", host], capture_output=True, timeout=2)
                subprocess.run(["gsettings", "set", "org.gnome.system.proxy.http", "port", str(port)], capture_output=True, timeout=2)
                subprocess.run(["gsettings", "set", "org.gnome.system.proxy.https", "host", host], capture_output=True, timeout=2)
                subprocess.run(["gsettings", "set", "org.gnome.system.proxy.https", "port", str(port)], capture_output=True, timeout=2)
                subprocess.run(["gsettings", "set", "org.gnome.system.proxy", "ignore-hosts", "['localhost', '127.0.0.0/8', '10.0.2.2', '::1']"], capture_output=True, timeout=2)
                subprocess.run(["gsettings", "set", "org.gnome.system.proxy", "mode", "manual"], capture_output=True, timeout=2)
                self._applied_desktop = True
            elif self._applied_desktop:
                subprocess.run(["gsettings", "set", "org.gnome.system.proxy", "mode", "none"], capture_output=True, timeout=2)
                self._applied_desktop = False
        except Exception:
            pass

    def _apply_kde(self, url: str) -> None:
        kwrite = shutil.which("kwriteconfig6") or shutil.which("kwriteconfig5")
        if not kwrite:
            return
        try:
            if url:
                subprocess.run([kwrite, "--file", "kioslaverc", "--group", "Proxy Settings", "--key", "ProxyType", "1"], capture_output=True, timeout=2)
                subprocess.run([kwrite, "--file", "kioslaverc", "--group", "Proxy Settings", "--key", "httpProxy", url], capture_output=True, timeout=2)
                subprocess.run([kwrite, "--file", "kioslaverc", "--group", "Proxy Settings", "--key", "httpsProxy", url], capture_output=True, timeout=2)
                self._applied_desktop = True
            elif self._applied_desktop:
                subprocess.run([kwrite, "--file", "kioslaverc", "--group", "Proxy Settings", "--key", "ProxyType", "0"], capture_output=True, timeout=2)
                self._applied_desktop = False
        except Exception:
            pass


class SleepGuard:
    """Holds a systemd-inhibit lock while prevent_sleep is requested by Lemon-UNR."""

    def __init__(self) -> None:
        self._lock = threading.Lock()
        self._proc = None

    def set_enabled(self, enabled: bool) -> None:
        with self._lock:
            if enabled:
                if self._proc is not None and self._proc.poll() is None:
                    return
                if not shutil.which("systemd-inhibit"):
                    return
                try:
                    self._proc = subprocess.Popen(
                        [
                            "systemd-inhibit",
                            "--what=idle:sleep",
                            "--who=Lemon-UNR",
                            "--why=Guest Tools prevent-sleep enabled",
                            "--mode=block",
                            "sleep",
                            "infinity",
                        ],
                        stdin=subprocess.DEVNULL,
                        stdout=subprocess.DEVNULL,
                        stderr=subprocess.DEVNULL,
                    )
                    log("prevent-sleep enabled via systemd-inhibit")
                except Exception as e:
                    log(f"systemd-inhibit failed: {e}")
                    self._proc = None
            else:
                self._stop_locked()

    def _stop_locked(self) -> None:
        if self._proc is not None:
            try:
                self._proc.terminate()
                self._proc.wait(timeout=2)
            except Exception:
                try:
                    self._proc.kill()
                except Exception:
                    pass
            self._proc = None
            log("prevent-sleep disabled")

    def active(self) -> bool:
        with self._lock:
            return self._proc is not None and self._proc.poll() is None

    def close(self) -> None:
        with self._lock:
            self._stop_locked()


class HostDNSForwarder:
    """Loopback UDP DNS forwarder (127.0.0.1:15353) -> POST /v1/dns-query."""

    def __init__(self, client: BridgeClient, listen_port: int = HOST_DNS_LISTEN_PORT, dropin_path: pathlib.Path = HOST_DNS_DROPIN_PATH) -> None:
        self.client = client
        self.listen_port = listen_port
        self.dropin_path = dropin_path
        self._lock = threading.Lock()
        self._sock = None
        self._thread = None
        self._stop = threading.Event()
        self.bound_port = 0

    def set_enabled(self, enabled: bool) -> None:
        with self._lock:
            if enabled:
                if self._sock is not None:
                    return
                try:
                    sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
                    sock.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
                    sock.bind(("127.0.0.1", self.listen_port))
                    sock.settimeout(0.5)
                    self._sock = sock
                    self.bound_port = sock.getsockname()[1]
                    self._stop.clear()
                    self._thread = threading.Thread(target=self._serve, name="host-dns", daemon=True)
                    self._thread.start()
                    log(f"Host DNS UDP forwarder listening on 127.0.0.1:{self.bound_port}")
                except Exception as e:
                    log(f"Host DNS forwarder bind failed: {e}")
                    self._sock = None
            else:
                self._stop_locked()

    def _stop_locked(self) -> None:
        self._stop.set()
        if self._sock is not None:
            try:
                self._sock.close()
            except OSError:
                pass
            self._sock = None
            self.bound_port = 0

    def _serve(self) -> None:
        while not self._stop.is_set():
            sock = self._sock
            if sock is None:
                break
            try:
                data, addr = sock.recvfrom(4096)
            except socket.timeout:
                continue
            except OSError:
                break
            if not data:
                continue
            threading.Thread(target=self._handle_one, args=(sock, data, addr), daemon=True).start()

    def _handle_one(self, sock: socket.socket, query: bytes, addr) -> None:
        try:
            with self.client.request(
                "POST",
                "/v1/dns-query",
                body=query,
                headers={"Content-Type": "application/dns-message"},
                timeout=6.0,
            ) as resp:
                reply = resp.read()
            if reply:
                sock.sendto(reply, addr)
        except Exception:
            pass

    def status(self, enabled: bool) -> tuple:
        """Return (host_dns_active, host_dns_config_stale)."""
        dropin_present = self.dropin_path.is_file()
        running = self._sock is not None
        if enabled:
            return (dropin_present and running), False
        return False, dropin_present

    def close(self) -> None:
        with self._lock:
            self._stop_locked()


def _parse_uri_list_paths(raw: bytes) -> list:
    paths = []
    for line in raw.decode("utf-8", "replace").splitlines():
        s = line.strip()
        if not s or s.startswith("#") or not s.startswith("file://"):
            continue
        parsed = urllib.parse.urlparse(s)
        local = urllib.parse.unquote(parsed.path)
        if local and local != "/" and os.path.exists(local):
            paths.append(local)
    return paths


def read_drag_files_x11() -> list:
    """Read file paths from X11 XdndSelection when xclip is available."""
    if not os.environ.get("DISPLAY") or not shutil.which("xclip"):
        return []
    try:
        r = subprocess.run(
            ["xclip", "-selection", "XdndSelection", "-t", "text/uri-list", "-o"],
            capture_output=True,
            timeout=0.35,
        )
        if r.returncode == 0 and r.stdout:
            return _parse_uri_list_paths(r.stdout)
    except Exception:
        pass
    return []


def read_drag_files_wayland_datacontrol() -> list:
    """Read local file URIs from wl-paste on data-control compositors (KDE/wlroots)."""
    if not os.environ.get("WAYLAND_DISPLAY") or not shutil.which("wl-paste"):
        return []
    try:
        r = subprocess.run(
            ["wl-paste", "--no-newline", "--type", "text/uri-list"],
            capture_output=True,
            timeout=0.35,
        )
        if r.returncode == 0 and r.stdout:
            return _parse_uri_list_paths(r.stdout)
    except Exception:
        pass
    return []


def resolve_drop_target_x11():
    """Return (wm_class, title, pid, kind) for the X11 window under cursor."""
    if not os.environ.get("DISPLAY") or not shutil.which("xdotool") or not shutil.which("xprop"):
        return "", "", 0, "none"
    try:
        loc = subprocess.run(["xdotool", "getmouselocation", "--shell"], capture_output=True, text=True, timeout=0.5)
        if loc.returncode != 0:
            return "", "", 0, "none"
        win_id = ""
        for ln in loc.stdout.splitlines():
            if ln.startswith("WINDOW="):
                win_id = ln.split("=", 1)[1].strip()
                break
        if not win_id or win_id == "0":
            return "", "", 0, "desktop"
        prop = subprocess.run(
            ["xprop", "-id", win_id, "WM_CLASS", "_NET_WM_PID", "_NET_WM_NAME", "_NET_WM_WINDOW_TYPE"],
            capture_output=True,
            text=True,
            timeout=0.5,
        )
        if prop.returncode != 0:
            return "", "", 0, "none"
        wm_cls, title, pid, wtype = "", "", 0, ""
        for ln in prop.stdout.splitlines():
            if ln.startswith("WM_CLASS"):
                m = re.findall(r'"([^"]+)"', ln)
                if m:
                    wm_cls = m[-1]
            elif ln.startswith("_NET_WM_PID"):
                m = re.search(r"=\s*(\d+)", ln)
                if m:
                    pid = int(m.group(1))
            elif ln.startswith("_NET_WM_NAME"):
                m = re.search(r'=\s*"(.*)"$', ln)
                if m:
                    title = m.group(1)
            elif ln.startswith("_NET_WM_WINDOW_TYPE"):
                wtype = ln
        if "DESKTOP" in wtype.upper():
            return wm_cls, title, pid, "desktop"
        if wm_cls or pid > 0:
            return wm_cls, title, pid, "window"
    except Exception:
        pass
    return "", "", 0, "none"


def resolve_drop_target_wlroots():
    """Return (wm_class, title, pid, kind) for focused window on Hyprland or Sway."""
    if shutil.which("hyprctl"):
        try:
            r = subprocess.run(["hyprctl", "activewindow", "-j"], capture_output=True, text=True, timeout=0.4)
            if r.returncode == 0 and r.stdout.strip():
                obj = json.loads(r.stdout)
                cls = str(obj.get("class") or obj.get("initialClass") or "")
                title = str(obj.get("title") or "")
                pid = int(obj.get("pid") or 0)
                if cls or pid > 0:
                    return cls, title, pid, "window"
        except Exception:
            pass
    if shutil.which("swaymsg"):
        try:
            r = subprocess.run(["swaymsg", "-t", "get_tree"], capture_output=True, text=True, timeout=0.5)
            if r.returncode == 0 and r.stdout.strip():
                def walk(node):
                    if node.get("focused"):
                        return node
                    for child in (node.get("nodes") or []) + (node.get("floating_nodes") or []):
                        hit = walk(child)
                        if hit is not None:
                            return hit
                    return None
                hit = walk(json.loads(r.stdout))
                if hit:
                    cls = str(hit.get("app_id") or (hit.get("window_properties") or {}).get("class") or "")
                    title = str(hit.get("name") or "")
                    pid = int(hit.get("pid") or 0)
                    if cls or pid > 0:
                        return cls, title, pid, "window"
        except Exception:
            pass
    return "", "", 0, "none"


def query_dolphin_dir():
    """Best-effort query of active KDE Dolphin folder path via session D-Bus."""
    if not shutil.which("gdbus"):
        return None
    try:
        names = subprocess.run(
            ["gdbus", "call", "--session", "--dest", "org.freedesktop.DBus", "--object-path", "/org/freedesktop/DBus", "--method", "org.freedesktop.DBus.ListNames"],
            capture_output=True,
            text=True,
            timeout=0.5,
        )
        if names.returncode != 0:
            return None
        dolphins = re.findall(r"org\.kde\.dolphin-\d+", names.stdout)
        for dest in dolphins:
            r = subprocess.run(
                ["gdbus", "call", "--session", "--dest", dest, "--object-path", "/dolphin/Dolphin_1", "--method", "org.freedesktop.DBus.Properties.Get", "org.qtproject.Qt.QWidget", "windowTitle"],
                capture_output=True,
                text=True,
                timeout=0.5,
            )
            if r.returncode == 0 and r.stdout:
                m = re.search(r"'([^']+)'", r.stdout)
                if m:
                    raw = m.group(1).split(" — ")[0].split(" - ")[0].strip()
                    cand = pathlib.Path(raw).expanduser()
                    if cand.is_dir():
                        return cand
    except Exception:
        pass
    return None


def resolve_file_manager_dir_by_title(title: str, pid: int):
    """Resolve folder path from file manager window title or /proc/<pid>/cwd."""
    t = (title or "").strip()
    for sep in (" — ", " - "):
        if sep in t:
            t = t.split(sep)[0].strip()
    if t:
        cand = pathlib.Path(t).expanduser()
        if cand.is_dir():
            return cand
        home_cand = pathlib.Path.home() / t
        if home_cand.is_dir():
            return home_cand
    if pid > 0:
        return resolve_terminal_cwd(pid)
    return None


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
        self.sleep_guard = SleepGuard()
        self.dns_forwarder = HostDNSForwarder(self.client)
        self.proxy_syncer = ProxySyncer()
        self.host_dns_enabled = False
        self.last_share_sig = None

    def _sync_shares_bookmarks(self, shared_drives: list, folders_count: int) -> None:
        folders = []
        if folders_count > 0:
            try:
                with self.client.request("GET", "/v1/folders", timeout=5.0) as resp:
                    folders = parse_folders_list(resp.read().decode("utf-8", "replace"))
            except Exception:
                pass
        sig = (tuple(shared_drives or []), tuple((f["id"], f["name"], f["mode"]) for f in folders))
        if sig == self.last_share_sig:
            return
        self.last_share_sig = sig

        parsed = urllib.parse.urlparse(self.client.base_url)
        host_port = parsed.netloc or "10.0.2.2:19847"
        vm_enc = urllib.parse.quote(self.vm_name, safe="")
        entries = [(f"dav://reims@{host_port}/dav/{vm_enc}/", f"Lemon-Shared ({self.vm_name})")]
        readme_lines = [
            f"Lemon-UNR WebDAV Shares (VM: {self.vm_name})",
            f"Default shared folder: dav://{host_port}/dav/{vm_enc}/  (synced to ~/Lemon-Shared)",
            "",
        ]
        for f in folders:
            fid_enc = urllib.parse.quote(f["id"], safe="")
            uri = f"dav://reims@{host_port}/dav-folders/{vm_enc}/{fid_enc}/"
            label = f"{f['name']} ({f['mode']})"
            entries.append((uri, label))
            readme_lines.append(f"Shared folder [{f['mode']}]: {f['name']} -> dav://{host_port}/dav-folders/{vm_enc}/{fid_enc}/")
        for drv in sorted(shared_drives or []):
            letter = str(drv).strip().upper()
            if len(letter) == 1 and letter.isalpha():
                uri = f"dav://reims@{host_port}/dav/{vm_enc}/drives/{letter}/"
                entries.append((uri, f"Windows {letter}: (ro)"))
                readme_lines.append(f"Windows drive [ro]: {letter}: -> dav://{host_port}/dav/{vm_enc}/drives/{letter}/")
        sync_gtk_bookmarks(GTK_BOOKMARKS_PATH, entries)
        if folders or shared_drives:
            try:
                SHARE_DIR.mkdir(parents=True, exist_ok=True)
                (SHARE_DIR / "README-Shares.txt").write_text("\n".join(readme_lines) + "\n", encoding="utf-8")
            except OSError:
                pass

    def config_sync_loop(self) -> None:
        while not self.stop_event.is_set():
            try:
                with self.client.request("GET", "/v1/config", timeout=6.0) as resp:
                    cfg = json.loads(resp.read().decode("utf-8", "replace"))
                if isinstance(cfg, dict):
                    self.sleep_guard.set_enabled(bool(cfg.get("prevent_sleep", False)))
                    dns_on = bool(cfg.get("host_dns_enabled", False))
                    self.host_dns_enabled = dns_on
                    self.dns_forwarder.set_enabled(dns_on)
                    self.proxy_syncer.apply(str(cfg.get("proxy_url") or ""))
                    drives = cfg.get("shared_drives") or []
                    fcount = int(cfg.get("shared_folders_count") or 0)
                    self._sync_shares_bookmarks(drives, fcount)
            except Exception:
                pass
            self.stop_event.wait(4.0)

    def heartbeat_loop(self) -> None:
        while not self.stop_event.is_set():
            try:
                dns_active, dns_stale = self.dns_forwarder.status(self.host_dns_enabled)
                payload = json.dumps({
                    "agent_version": AGENT_VERSION,
                    "mount_mode": "sync",
                    "sleep_active": self.sleep_guard.active(),
                    "host_dns_active": dns_active,
                    "host_dns_config_stale": dns_stale,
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

    def _resolve_drop_target_dir(self, rx: float, ry: float):
        """Resolve where host-dropped files should land across GNOME, KDE, wlroots, and X11."""
        desktop = resolve_desktop_dir()
        wm_cls, title, gtk_path, pid, kind = self.clip._gnome.resolve_drop_target(rx, ry)
        if kind == "none":
            wm_cls, title, pid, kind = resolve_drop_target_x11()
            gtk_path = ""
        if kind == "none":
            wm_cls, title, pid, kind = resolve_drop_target_wlroots()
            gtk_path = ""
        low_cls = (wm_cls or "").lower()
        if kind == "window":
            if "nautilus" in low_cls or low_cls == "files":
                win_map = self.clip._gnome.query_nautilus_windows()
                ndir = match_nautilus_dir(win_map, gtk_path, title)
                if ndir is not None:
                    return ndir, ndir.name, False
            if "dolphin" in low_cls:
                ddir = query_dolphin_dir() or resolve_file_manager_dir_by_title(title, pid)
                if ddir is not None:
                    return ddir, ddir.name, False
            if any(tok in low_cls for tok in ("thunar", "nemo", "pcmanfm", "caja")):
                fdir = resolve_file_manager_dir_by_title(title, pid)
                if fdir is not None:
                    return fdir, fdir.name, False
            if any(tok in low_cls for tok in TERMINAL_WM_CLASSES):
                tdir = resolve_terminal_cwd(pid)
                if tdir is not None:
                    return tdir, tdir.name, False
            return desktop, desktop.name, True
        return desktop, desktop.name, False

    def dnd_inbox_loop(self) -> None:
        while not self.stop_event.is_set():
            try:
                with self.client.request("GET", "/v1/dnd/inbox?wait=15", timeout=22.0) as resp:
                    if resp.status == 204:
                        continue
                    drop_id = resp.headers.get("X-Drop-Id") or ""
                    rx_raw = resp.headers.get("X-Drop-X")
                    ry_raw = resp.headers.get("X-Drop-Y")
                    resp.read()
                    if not drop_id:
                        continue
                    try:
                        rx = float(rx_raw) if rx_raw is not None else -1.0
                        ry = float(ry_raw) if ry_raw is not None else -1.0
                    except ValueError:
                        rx, ry = -1.0, -1.0

                    target_dir, dest_label, copy_uri_clip = self._resolve_drop_target_dir(rx, ry)
                    status = "ok"
                    extracted = []
                    try:
                        q = urllib.parse.urlencode({"id": drop_id})
                        with self.client.request("GET", f"/v1/dnd/inbox/archive?{q}", timeout=180.0) as tar_resp:
                            extracted = safe_extract_tar(tar_resp, target_dir, unique_top=True)
                    except Exception as e:
                        log(f"DnD extract failed ({drop_id}): {e}")
                        status = "extract_error"
                    if status == "ok" and extracted:
                        log(f"DnD delivered {len(extracted)} item(s) to {target_dir}")
                        if copy_uri_clip and self.clip.available():
                            uris = "\r\n".join(p.resolve().as_uri() for p in extracted) + "\r\n"
                            with self.clip_lock:
                                self.last_clip_hash = text_hash(uris.encode("utf-8"))
                                self.last_clip_applied_at = time.monotonic()
                            self.clip.write("text/uri-list", uris.encode("utf-8"))
                        names_preview = ", ".join(p.name for p in extracted[:3])
                        if len(extracted) > 3:
                            names_preview += f" (+{len(extracted) - 3})"
                        notify_desktop(f"已保存到 {dest_label}", names_preview)
                    ack_q = urllib.parse.urlencode({"id": drop_id, "status": status, "dest": dest_label})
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

    def _read_drag_files_fallback(self):
        """Fallback drag-out file reader for X11 (XdndSelection) and KDE/wlroots data-control."""
        paths = read_drag_files_x11()
        if paths:
            return paths
        if self.clip._mode() == "wayland-datacontrol":
            return read_drag_files_wayland_datacontrol()
        return []

    def dnd_out_loop(self) -> None:
        init_serial, _, _ = self.clip._gnome.get_drag_files()
        last_drag_serial = init_serial if init_serial is not None else 0
        last_fallback_sig = None
        while not self.stop_event.is_set():
            try:
                with self.client.request("GET", "/v1/dnd/drag-out?wait=15", timeout=22.0) as resp:
                    if resp.status == 204:
                        continue
                    drag_id = resp.headers.get("X-Drag-Id") or ""
                    drag_mode = (resp.headers.get("X-Drag-Mode") or "probe").strip().lower()
                    resp.read()
                    if not drag_id:
                        continue
                    if drag_mode == "baseline":
                        cur_serial, _, _ = self.clip._gnome.get_drag_files()
                        if cur_serial is not None:
                            last_drag_serial = cur_serial
                        else:
                            last_fallback_sig = tuple(self._read_drag_files_fallback())
                        q = urllib.parse.urlencode({"id": drag_id, "status": "baseline"})
                        try:
                            with self.client.request("POST", f"/v1/dnd/drag-out/result?{q}", body=b"", timeout=5.0):
                                pass
                        except Exception:
                            pass
                        continue

                    # Wait briefly while Mutter finishes SELECTION_DND transfer_async,
                    # or fall back to X11 XdndSelection / wlroots-KDE data-control.
                    cur_serial, paths, pending = None, [], False
                    deadline = time.monotonic() + 0.35
                    while True:
                        cur_serial, paths, pending = self.clip._gnome.get_drag_files()
                        if cur_serial is None:
                            break
                        if not pending and cur_serial != last_drag_serial and paths:
                            break
                        if not pending and cur_serial != last_drag_serial and not paths:
                            break
                        if time.monotonic() >= deadline:
                            break
                        self.stop_event.wait(0.035)

                    if cur_serial is None:
                        fb_paths = self._read_drag_files_fallback()
                        fb_sig = tuple(fb_paths)
                        if fb_paths and fb_sig != last_fallback_sig:
                            valid = fb_paths
                            last_fallback_sig = fb_sig
                        else:
                            valid = []
                    else:
                        valid = [p for p in paths if p and p != "/" and os.path.exists(p)]
                        if cur_serial == last_drag_serial:
                            valid = []
                        elif not valid:
                            last_drag_serial = cur_serial

                    if not valid:
                        q = urllib.parse.urlencode({"id": drag_id, "status": "empty"})
                        try:
                            with self.client.request("POST", f"/v1/dnd/drag-out/result?{q}", body=b"", timeout=5.0):
                                pass
                        except Exception:
                            pass
                        continue

                    uploaded = False
                    try:
                        APP_DIR.mkdir(parents=True, exist_ok=True)
                        count = build_drag_out_tar(valid, DND_OUT_TMP)
                        if count > 0:
                            size = DND_OUT_TMP.stat().st_size
                            q = urllib.parse.urlencode({"id": drag_id})
                            with open(DND_OUT_TMP, "rb") as fh:
                                with self.client.request(
                                    "POST",
                                    f"/v1/dnd/drag-out/upload?{q}",
                                    body=fh,
                                    headers={
                                        "Content-Type": "application/x-tar",
                                        "Content-Length": str(size),
                                    },
                                    timeout=180.0,
                                ):
                                    pass
                            last_drag_serial = cur_serial
                            uploaded = True
                            log(f"DnD dragged out {count} item(s) to Windows")
                    except Exception as e:
                        log(f"DnD drag-out upload failed ({drag_id}): {e}")
                    finally:
                        try:
                            DND_OUT_TMP.unlink(missing_ok=True)
                        except OSError:
                            pass
                    if not uploaded:
                        q = urllib.parse.urlencode({"id": drag_id, "status": "error"})
                        try:
                            with self.client.request("POST", f"/v1/dnd/drag-out/result?{q}", body=b"", timeout=5.0):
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
            threading.Thread(target=self.config_sync_loop, name="config-sync", daemon=True),
            threading.Thread(target=self.heartbeat_loop, name="heartbeat", daemon=True),
            threading.Thread(target=self.clipboard_h2g_loop, name="clip-h2g", daemon=True),
            threading.Thread(target=self.clipboard_g2h_loop, name="clip-g2h", daemon=True),
            threading.Thread(target=self.text_input_loop, name="text-input", daemon=True),
            threading.Thread(target=self.dnd_inbox_loop, name="dnd-inbox", daemon=True),
            threading.Thread(target=self.dnd_out_loop, name="dnd-out", daemon=True),
            threading.Thread(target=self.file_sync_loop, name="file-sync", daemon=True),
        ]
        for th in threads:
            th.start()
        try:
            while not self.stop_event.is_set():
                self.stop_event.wait(1.0)
        finally:
            self.sleep_guard.close()
            self.dns_forwarder.close()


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
