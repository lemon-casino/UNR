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

import hashlib
import io
import json
import os
import pathlib
import shlex
import shutil
import signal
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


class ClipboardBackend:
    """Thin wrapper over wl-copy/wl-paste (Wayland) or xclip/xsel (X11)."""

    def __init__(self) -> None:
        self._lock = threading.Lock()
        self._copy_proc = None

    def _mode(self) -> str:
        if os.environ.get("WAYLAND_DISPLAY") and shutil.which("wl-copy") and shutil.which("wl-paste"):
            return "wayland"
        if os.environ.get("DISPLAY"):
            if shutil.which("xclip"):
                return "xclip"
            if shutil.which("xsel"):
                return "xsel"
        # Fallback: try wl-copy if XDG_RUNTIME_DIR has a wayland socket
        xdg = os.environ.get("XDG_RUNTIME_DIR") or f"/run/user/{os.getuid()}"
        if shutil.which("wl-copy") and shutil.which("wl-paste"):
            for name in ("wayland-0", "wayland-1"):
                if (pathlib.Path(xdg) / name).exists():
                    os.environ.setdefault("WAYLAND_DISPLAY", name)
                    os.environ.setdefault("XDG_RUNTIME_DIR", xdg)
                    return "wayland"
        if shutil.which("xclip"):
            os.environ.setdefault("DISPLAY", ":0")
            return "xclip"
        return "none"

    def available(self) -> bool:
        return self._mode() != "none"

    def list_types(self) -> list:
        mode = self._mode()
        try:
            if mode == "wayland":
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
        """Return (kind, bytes) where kind is 'text', 'png', or ''."""
        mode = self._mode()
        if mode == "none":
            return "", b""
        types = set(self.list_types())
        try:
            if "image/png" in types and not any(t.startswith("text/plain") or t == "UTF8_STRING" for t in types):
                if mode == "wayland":
                    r = subprocess.run(["wl-paste", "--no-newline", "--type", "image/png"], capture_output=True, timeout=3)
                    if r.returncode == 0 and r.stdout.startswith(b"\x89PNG"):
                        return "png", r.stdout
                elif mode == "xclip":
                    r = subprocess.run(["xclip", "-selection", "clipboard", "-t", "image/png", "-o"], capture_output=True, timeout=3)
                    if r.returncode == 0 and r.stdout.startswith(b"\x89PNG"):
                        return "png", r.stdout
            if mode == "wayland":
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
            # Clean up any previous background wl-copy holder before replacing.
            if self._copy_proc is not None and self._copy_proc.poll() is None:
                try:
                    self._copy_proc.terminate()
                except Exception:
                    pass
                self._copy_proc = None
            try:
                if mode == "wayland":
                    cmd = ["wl-copy", "--type", mime_type]
                    p = subprocess.Popen(cmd, stdin=subprocess.PIPE, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
                    assert p.stdin is not None
                    p.stdin.write(data)
                    p.stdin.close()
                    self._copy_proc = p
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
            if not self.clip.available():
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
