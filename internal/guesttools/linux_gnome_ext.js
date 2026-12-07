// Lemon-UNR Guest Clipboard Extension for GNOME Shell (45–50).
// Bridges Mutter's native Meta.Selection + St.Clipboard to the local
// lemon-guest-agent over Session D-Bus (org.lemonunr.GuestClipboard)
// without spawning wl-clipboard popup surfaces or stealing focus.

import GLib from 'gi://GLib';
import Gio from 'gi://Gio';
import Meta from 'gi://Meta';
import St from 'gi://St';
import {Extension} from 'resource:///org/gnome/shell/extensions/extension.js';

const BUS_NAME = 'org.lemonunr.GuestClipboard';
const OBJECT_PATH = '/org/lemonunr/GuestClipboard';
const MAX_CLIP_BYTES = 32 * 1024 * 1024;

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
    <signal name="Changed">
      <arg type="u" name="serial"/>
    </signal>
  </interface>
</node>`;

export default class LemonClipboardExtension extends Extension {
    enable() {
        this._serial = 1;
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
            this._selSigId = this._selection.connect('owner-changed', (_sel, type, _src) => {
                if (type === Meta.SelectionType.SELECTION_CLIPBOARD) {
                    this._serial = (this._serial + 1) >>> 0;
                    if (this._serial === 0)
                        this._serial = 1;
                    try {
                        this._dbus?.emit_signal('Changed', new GLib.Variant('(u)', [this._serial]));
                    } catch (_e) {
                        // Ignore D-Bus emit errors during shell teardown.
                    }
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
    }

    PingAsync(_params, invocation) {
        invocation.return_value(new GLib.Variant('(u)', [this._serial >>> 0]));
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
