// Lemon-UNR Guest Clipboard & DnD Extension for GNOME Shell (45–50).
// Bridges Mutter's native Meta.Selection + St.Clipboard to the local
// lemon-guest-agent over Session D-Bus (org.lemonunr.GuestClipboard):
//   - Zero-popup bidirectional clipboard sync (text, PNG images, file URIs)
//   - Live Wayland drag-and-drop source capture (Meta.SelectionType.SELECTION_DND)
//     for dragging files out of Linux directly to Windows
//   - Window hit-testing at normalized drop coordinates so files dropped from
//     Windows land in the open folder / terminal window under the cursor

import GLib from 'gi://GLib';
import Gio from 'gi://Gio';
import Meta from 'gi://Meta';
import St from 'gi://St';
import {Extension} from 'resource:///org/gnome/shell/extensions/extension.js';

const BUS_NAME = 'org.lemonunr.GuestClipboard';
const OBJECT_PATH = '/org/lemonunr/GuestClipboard';
const MAX_CLIP_BYTES = 32 * 1024 * 1024;
const MAX_DND_URI_BYTES = 262144;

const IFACE_XML = `
<node>
  <interface name="${BUS_NAME}">
    <method name="Ping">
      <arg type="u" direction="out" name="serial"/>
    </method>
    <method name="GetClipboard">
      <arg type="s" direction="out" name="mime"/>
      <arg type="s" direction="out" name="b64data"/>
      <arg type="u" direction="out" name="serial"/>
    </method>
    <method name="SetClipboard">
      <arg type="s" direction="in" name="mime"/>
      <arg type="s" direction="in" name="b64data"/>
      <arg type="b" direction="out" name="ok"/>
      <arg type="u" direction="out" name="serial"/>
    </method>
    <method name="SetClipboardFile">
      <arg type="s" direction="in" name="mime"/>
      <arg type="s" direction="in" name="path"/>
      <arg type="b" direction="out" name="ok"/>
      <arg type="u" direction="out" name="serial"/>
    </method>
    <method name="GetDragFiles">
      <arg type="u" direction="out" name="serial"/>
      <arg type="as" direction="out" name="paths"/>
      <arg type="b" direction="out" name="pending"/>
    </method>
    <method name="ResolveDropTarget">
      <arg type="d" direction="in" name="rx"/>
      <arg type="d" direction="in" name="ry"/>
      <arg type="s" direction="out" name="wmClass"/>
      <arg type="s" direction="out" name="title"/>
      <arg type="s" direction="out" name="gtkPath"/>
      <arg type="u" direction="out" name="pid"/>
      <arg type="s" direction="out" name="kind"/>
    </method>
    <signal name="Changed">
      <arg type="u" name="serial"/>
    </signal>
  </interface>
</node>`;

function parseFileURIList(rawText) {
    const out = [];
    const seen = new Set();
    for (const rawLine of rawText.split(/\r?\n/)) {
        const line = rawLine.trim();
        if (!line || line.startsWith('#') || line === 'copy' || line === 'cut')
            continue;
        let path = '';
        if (line.startsWith('file://')) {
            try {
                const [fname] = GLib.filename_from_uri(line);
                path = fname || '';
            } catch (_e) {
                path = '';
            }
        } else if (line.startsWith('/')) {
            path = line;
        }
        if (path && !seen.has(path)) {
            seen.add(path);
            out.push(path);
        }
    }
    return out;
}

export default class LemonClipboardExtension extends Extension {
    enable() {
        this._serial = 1;
        this._dragSerial = 1;
        this._lastDragPaths = [];
        this._dragPending = false;
        this._dbus = null;
        this._busNameId = 0;
        this._selection = null;
        this._selSigId = 0;
        this._allowedDir = GLib.build_filenamev([
            GLib.get_home_dir(),
            '.local',
            'share',
            'lemon-guest-tools',
        ]) + '/';

        this._dbus = Gio.DBusExportedObject.wrapJSObject(IFACE_XML, this);
        this._dbus.export(Gio.DBus.session, OBJECT_PATH);
        this._busNameId = Gio.bus_own_name(
            Gio.BusType.SESSION,
            BUS_NAME,
            Gio.BusNameOwnerFlags.REPLACE | Gio.BusNameOwnerFlags.ALLOW_REPLACEMENT,
            null,
            null,
            null
        );

        if (typeof global !== 'undefined' && global.display && global.display.get_selection) {
            this._selection = global.display.get_selection();
            this._selSigId = this._selection.connect('owner-changed', (sel, type, source) => {
                if (type === Meta.SelectionType.SELECTION_CLIPBOARD) {
                    this._serial = (this._serial + 1) >>> 0;
                    if (this._serial === 0)
                        this._serial = 1;
                    try {
                        this._dbus?.emit_signal('Changed', new GLib.Variant('(u)', [this._serial]));
                    } catch (_e) {
                        // Ignore D-Bus emit errors during shell teardown.
                    }
                } else if (type === Meta.SelectionType.SELECTION_DND && source) {
                    this._captureDragSource(sel, source);
                }
            });
        }
    }

    disable() {
        if (this._selection && this._selSigId) {
            this._selection.disconnect(this._selSigId);
            this._selSigId = 0;
            this._selection = null;
        }
        if (this._dbus) {
            try {
                this._dbus.flush();
            } catch (_e) {
                // ignore
            }
            this._dbus.unexport();
            this._dbus = null;
        }
        if (this._busNameId) {
            Gio.bus_unown_name(this._busNameId);
            this._busNameId = 0;
        }
        this._lastDragPaths = [];
        this._dragPending = false;
    }

    _captureDragSource(sel, source) {
        this._dragSerial = (this._dragSerial + 1) >>> 0;
        if (this._dragSerial === 0)
            this._dragSerial = 1;
        const reqSerial = this._dragSerial;
        this._lastDragPaths = [];
        this._dragPending = true;

        let mimes = [];
        try {
            mimes = sel.get_mimetypes(Meta.SelectionType.SELECTION_DND) ?? [];
        } catch (_e) {
            mimes = [];
        }
        if ((!mimes || mimes.length === 0) && source && typeof source.get_mimetypes === 'function') {
            try {
                mimes = source.get_mimetypes() ?? [];
            } catch (_e) {
                mimes = [];
            }
        }

        let chosen = '';
        if (mimes.includes('text/uri-list'))
            chosen = 'text/uri-list';
        else if (mimes.includes('x-special/gnome-copied-files'))
            chosen = 'x-special/gnome-copied-files';

        if (!chosen) {
            this._dragPending = false;
            return;
        }

        try {
            const stream = Gio.MemoryOutputStream.new_resizable();
            sel.transfer_async(
                Meta.SelectionType.SELECTION_DND,
                chosen,
                MAX_DND_URI_BYTES,
                stream,
                null,
                (s, res) => {
                    try {
                        s.transfer_finish(res);
                        stream.close(null);
                        if (this._dragSerial !== reqSerial)
                            return;
                        const bytes = stream.steal_as_bytes();
                        if (bytes && bytes.get_size() > 0) {
                            const text = new TextDecoder('utf-8').decode(bytes.toArray());
                            this._lastDragPaths = parseFileURIList(text);
                        }
                    } catch (_e) {
                        // Drag canceled or non-file source.
                    } finally {
                        if (this._dragSerial === reqSerial)
                            this._dragPending = false;
                    }
                }
            );
        } catch (_e) {
            if (this._dragSerial === reqSerial)
                this._dragPending = false;
        }
    }

    PingAsync(_params, invocation) {
        invocation.return_value(new GLib.Variant('(u)', [this._serial >>> 0]));
    }

    GetDragFilesAsync(_params, invocation) {
        invocation.return_value(new GLib.Variant('(uasb)', [
            this._dragSerial >>> 0,
            this._lastDragPaths,
            Boolean(this._dragPending),
        ]));
    }

    ResolveDropTargetAsync(params, invocation) {
        try {
            const [rx, ry] = params;
            let gx = 0;
            let gy = 0;
            if (rx >= 0 && rx <= 1 && ry >= 0 && ry <= 1 && typeof global !== 'undefined' && global.stage) {
                const [stageW, stageH] = global.stage.get_size();
                gx = Math.round(rx * stageW);
                gy = Math.round(ry * stageH);
            } else if (typeof global !== 'undefined' && global.get_pointer) {
                const [px, py] = global.get_pointer();
                gx = px;
                gy = py;
            }

            if (typeof global !== 'undefined' && global.display) {
                const activeWs = global.workspace_manager
                    ? global.workspace_manager.get_active_workspace()
                    : null;
                const normalWins = global.display.get_tab_list(Meta.TabList.NORMAL, null) ?? [];
                const stacked = global.display.sort_windows_by_stacking(normalWins) ?? normalWins;
                for (let i = stacked.length - 1; i >= 0; i--) {
                    const win = stacked[i];
                    if (!win || win.minimized)
                        continue;
                    if (!win.is_on_all_workspaces() && activeWs && win.get_workspace() !== activeWs)
                        continue;
                    const rect = win.get_frame_rect();
                    if (gx >= rect.x && gx < rect.x + rect.width && gy >= rect.y && gy < rect.y + rect.height) {
                        const wmClass = win.get_wm_class() || '';
                        const title = win.get_title() || '';
                        const gtkPath = (typeof win.get_gtk_window_object_path === 'function'
                            ? win.get_gtk_window_object_path()
                            : '') || '';
                        const pid = (typeof win.get_pid === 'function' ? win.get_pid() : 0) >>> 0;
                        invocation.return_value(new GLib.Variant('(sssus)', [wmClass, title, gtkPath, pid, 'window']));
                        return;
                    }
                }
            }
            invocation.return_value(new GLib.Variant('(sssus)', ['', '', '', 0, 'desktop']));
        } catch (e) {
            invocation.return_dbus_error(`${BUS_NAME}.Failed`, String(e));
        }
    }

    GetClipboardAsync(_params, invocation) {
        try {
            const cb = St.Clipboard.get_default();
            const clipType = St.ClipboardType.CLIPBOARD;
            const mimes = cb.get_mimetypes(clipType) ?? [];
            const serial = this._serial >>> 0;

            if (mimes.includes('x-kde-passwordManagerHint')) {
                invocation.return_value(new GLib.Variant('(ssu)', ['', '', serial]));
                return;
            }

            const hasText = mimes.some(
                m => m === 'text/plain;charset=utf-8' || m === 'text/plain' || m === 'UTF8_STRING'
            );

            if (mimes.includes('image/png') && !hasText) {
                cb.get_content(clipType, 'image/png', (_c, bytes) => {
                    try {
                        if (!bytes || bytes.get_size() === 0 || bytes.get_size() > MAX_CLIP_BYTES) {
                            invocation.return_value(new GLib.Variant('(ssu)', ['', '', this._serial >>> 0]));
                            return;
                        }
                        const b64 = GLib.base64_encode(bytes.toArray());
                        invocation.return_value(new GLib.Variant('(ssu)', ['image/png', b64, this._serial >>> 0]));
                    } catch (_e) {
                        invocation.return_value(new GLib.Variant('(ssu)', ['', '', this._serial >>> 0]));
                    }
                });
                return;
            }

            if (hasText) {
                cb.get_text(clipType, (_c, text) => {
                    try {
                        if (!text) {
                            invocation.return_value(new GLib.Variant('(ssu)', ['', '', this._serial >>> 0]));
                            return;
                        }
                        const raw = new TextEncoder().encode(text);
                        if (raw.length === 0 || raw.length > MAX_CLIP_BYTES) {
                            invocation.return_value(new GLib.Variant('(ssu)', ['', '', this._serial >>> 0]));
                            return;
                        }
                        const b64 = GLib.base64_encode(raw);
                        invocation.return_value(new GLib.Variant('(ssu)', ['text/plain;charset=utf-8', b64, this._serial >>> 0]));
                    } catch (_e) {
                        invocation.return_value(new GLib.Variant('(ssu)', ['', '', this._serial >>> 0]));
                    }
                });
                return;
            }

            invocation.return_value(new GLib.Variant('(ssu)', ['', '', serial]));
        } catch (e) {
            invocation.return_dbus_error(`${BUS_NAME}.Failed`, String(e));
        }
    }

    _applyClipboard(mime, raw) {
        if (!raw || raw.length === 0 || raw.length > MAX_CLIP_BYTES)
            return false;
        const cb = St.Clipboard.get_default();
        const clipType = St.ClipboardType.CLIPBOARD;
        if (mime.startsWith('text/plain')) {
            const text = new TextDecoder('utf-8').decode(raw);
            cb.set_text(clipType, text);
            return true;
        }
        cb.set_content(clipType, mime, new GLib.Bytes(raw));
        return true;
    }

    SetClipboardAsync(params, invocation) {
        try {
            const [mime, b64] = params;
            const raw = GLib.base64_decode(b64);
            const ok = this._applyClipboard(mime, raw);
            invocation.return_value(new GLib.Variant('(bu)', [ok, this._serial >>> 0]));
        } catch (e) {
            invocation.return_dbus_error(`${BUS_NAME}.Failed`, String(e));
        }
    }

    SetClipboardFileAsync(params, invocation) {
        try {
            const [mime, filePath] = params;
            const canonical = GLib.canonicalize_filename(filePath, null);
            if (!canonical.startsWith(this._allowedDir)) {
                invocation.return_dbus_error(`${BUS_NAME}.Denied`, 'path outside lemon-guest-tools directory');
                return;
            }
            const file = Gio.File.new_for_path(canonical);
            const [loaded, raw] = file.load_contents(null);
            if (!loaded) {
                invocation.return_value(new GLib.Variant('(bu)', [false, this._serial >>> 0]));
                return;
            }
            const ok = this._applyClipboard(mime, raw);
            invocation.return_value(new GLib.Variant('(bu)', [ok, this._serial >>> 0]));
        } catch (e) {
            invocation.return_dbus_error(`${BUS_NAME}.Failed`, String(e));
        }
    }
}
