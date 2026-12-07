#!/bin/sh
set -eu

SRC_DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
APP_DIR="$HOME/.local/share/lemon-guest-tools"
SHARE_DIR="$HOME/Lemon-Shared"
UNIT_DIR="$HOME/.config/systemd/user"
UNIT_FILE="$UNIT_DIR/lemon-guest-agent.service"

echo "=== Lemon-UNR Linux Guest Tools Installer ==="

if ! command -v python3 >/dev/null 2>&1; then
    echo "Error: python3 is required to run Lemon Guest Tools." >&2
    exit 1
fi

mkdir -p "$APP_DIR" "$SHARE_DIR"
cp "$SRC_DIR/config" "$APP_DIR/config"
chmod 600 "$APP_DIR/config"
cp "$SRC_DIR/lemon-guest-agent.py" "$APP_DIR/lemon-guest-agent.py"
chmod 755 "$APP_DIR/lemon-guest-agent.py"
if [ -f "$SRC_DIR/uninstall.sh" ]; then
    cp "$SRC_DIR/uninstall.sh" "$APP_DIR/uninstall.sh"
    chmod 755 "$APP_DIR/uninstall.sh"
fi
for helper in enable-host-dns.sh disable-host-dns.sh; do
    if [ -f "$SRC_DIR/$helper" ]; then
        cp "$SRC_DIR/$helper" "$APP_DIR/$helper"
        chmod 755 "$APP_DIR/$helper"
    fi
done

# Wire managed shell proxy env sourcing so host proxy sharing applies in new shells.
PROXY_ENV="$APP_DIR/proxy.env"
[ -f "$PROXY_ENV" ] || : > "$PROXY_ENV"
for rc in "$HOME/.profile" "$HOME/.bashrc" "$HOME/.zshrc"; do
    if [ "$rc" = "$HOME/.profile" ] || [ -f "$rc" ]; then
        if ! grep -q ">>> lemon-guest-tools proxy >>>" "$rc" 2>/dev/null; then
            cat >> "$rc" <<'RCEOF'
# >>> lemon-guest-tools proxy >>>
[ -f "$HOME/.local/share/lemon-guest-tools/proxy.env" ] && . "$HOME/.local/share/lemon-guest-tools/proxy.env"
# <<< lemon-guest-tools proxy <<<
RCEOF
        fi
    fi
done

# Create a convenient Desktop link to ~/Lemon-Shared (respecting localized XDG desktop dirs).
DESKTOP_DIR=""
if command -v xdg-user-dir >/dev/null 2>&1; then
    DESKTOP_DIR=$(xdg-user-dir DESKTOP 2>/dev/null || true)
fi
[ -n "$DESKTOP_DIR" ] && [ -d "$DESKTOP_DIR" ] || DESKTOP_DIR="$HOME/Desktop"
if [ -d "$DESKTOP_DIR" ] && [ ! -e "$DESKTOP_DIR/Lemon-Shared" ]; then
    ln -s "$SHARE_DIR" "$DESKTOP_DIR/Lemon-Shared" 2>/dev/null || true
fi

GNOME_EXT_UUID="lemon-clipboard@lemon-unr.local"
GNOME_EXT_DIR="$HOME/.local/share/gnome-shell/extensions/$GNOME_EXT_UUID"
GNOME_EXT_INSTALLED=0

# Install native GNOME Shell clipboard extension on GNOME desktops so Wayland
# clipboard sync runs silently via Mutter's St.Clipboard (zero wl-clipboard Dock popups).
if [ -f "$SRC_DIR/gnome-clipboard-ext.js" ] && { command -v gnome-shell >/dev/null 2>&1 || printf '%s' "${XDG_CURRENT_DESKTOP:-}" | grep -qi gnome; }; then
    mkdir -p "$GNOME_EXT_DIR"
    cp "$SRC_DIR/gnome-clipboard-ext.js" "$GNOME_EXT_DIR/extension.js"
    cat > "$GNOME_EXT_DIR/metadata.json" <<'EOF'
{
  "uuid": "lemon-clipboard@lemon-unr.local",
  "name": "Lemon-UNR Guest Clipboard & DnD",
  "description": "Zero-popup clipboard and bidirectional drag-and-drop bridge for Lemon-UNR Linux Guest Tools on GNOME Wayland",
  "version": 2,
  "shell-version": ["45", "46", "47", "48", "49", "50"]
}
EOF
    if command -v gnome-extensions >/dev/null 2>&1; then
        gnome-extensions enable "$GNOME_EXT_UUID" 2>/dev/null || true
    fi
    if command -v gsettings >/dev/null 2>&1; then
        python3 - "$GNOME_EXT_UUID" <<'PYEOF' 2>/dev/null || true
import ast, subprocess, sys
uuid = sys.argv[1]
def read_list(key):
    raw = subprocess.check_output(["gsettings", "get", "org.gnome.shell", key], text=True).strip()
    return [] if raw.startswith("@as") else list(ast.literal_eval(raw))
def write_list(key, items):
    val = "@as []" if not items else "[" + ", ".join(repr(x) for x in items) + "]"
    subprocess.run(["gsettings", "set", "org.gnome.shell", key, val], check=False)
disabled = read_list("disabled-extensions")
if uuid in disabled:
    write_list("disabled-extensions", [x for x in disabled if x != uuid])
enabled = read_list("enabled-extensions")
if uuid not in enabled:
    enabled.append(uuid)
    write_list("enabled-extensions", enabled)
PYEOF
    fi
    GNOME_EXT_INSTALLED=1
fi

# Best-effort clipboard utility check (non-fatal if offline or sudo unavailable).
ensure_clip_pkg() {
    pkg="$1"
    echo "Installing clipboard helper ($pkg) for host<->guest clipboard sync..."
    if command -v dnf >/dev/null 2>&1; then
        sudo -n dnf install -y "$pkg" 2>/dev/null || sudo dnf install -y "$pkg" || true
    elif command -v apt-get >/dev/null 2>&1; then
        sudo apt-get update -qq && sudo apt-get install -y "$pkg" || true
    elif command -v pacman >/dev/null 2>&1; then
        sudo pacman -Sy --noconfirm "$pkg" || true
    elif command -v zypper >/dev/null 2>&1; then
        sudo zypper --non-interactive install "$pkg" || true
    fi
}

if [ -n "${WAYLAND_DISPLAY:-}" ]; then
    if ! command -v wl-copy >/dev/null 2>&1 || ! command -v wl-paste >/dev/null 2>&1; then
        ensure_clip_pkg wl-clipboard
    fi
elif [ -n "${DISPLAY:-}" ]; then
    if ! command -v xclip >/dev/null 2>&1 && ! command -v xsel >/dev/null 2>&1; then
        ensure_clip_pkg xclip
    fi
fi

# Stop any prior non-systemd instance.
pkill -f "$APP_DIR/lemon-guest-agent.py" 2>/dev/null || true

# Install & start systemd user service when systemd user bus is available.
STARTED=0
if command -v systemctl >/dev/null 2>&1 && systemctl --user show-environment >/dev/null 2>&1; then
    mkdir -p "$UNIT_DIR"
    cat > "$UNIT_FILE" <<EOF
[Unit]
Description=Lemon-UNR Linux Guest Tools Agent
After=graphical-session.target

[Service]
Type=simple
ExecStart=/usr/bin/env python3 $APP_DIR/lemon-guest-agent.py
Restart=always
RestartSec=2

[Install]
WantedBy=default.target
EOF
    systemctl --user import-environment WAYLAND_DISPLAY DISPLAY XDG_RUNTIME_DIR DBUS_SESSION_BUS_ADDRESS XDG_CURRENT_DESKTOP 2>/dev/null || true
    systemctl --user daemon-reload
    systemctl --user enable --now lemon-guest-agent.service
    systemctl --user restart lemon-guest-agent.service
    STARTED=1
fi

if [ "$STARTED" -eq 0 ]; then
    nohup python3 "$APP_DIR/lemon-guest-agent.py" >"$APP_DIR/agent.log" 2>&1 </dev/null &
fi

# Verify live connectivity to Lemon-UNR host bridge.
# shellcheck disable=SC1091
. "$APP_DIR/config"
if command -v curl >/dev/null 2>&1; then
    if curl -fsS -m 5 -H "Authorization: Bearer $REIMS_TOKEN" "$REIMS_HOST_URL/v1/ping" >/dev/null 2>&1; then
        echo ""
        echo "OK: Connected to Lemon-UNR host bridge ($REIMS_HOST_URL)."
    else
        echo ""
        echo "Installed, but could not reach $REIMS_HOST_URL yet (make sure NAT networking is enabled)."
    fi
fi

echo "Shared folder: $SHARE_DIR (and ~/Desktop/Lemon-Shared)"
echo "WebDAV URL:    dav://10.0.2.2:${REIMS_HOST_PORT:-19847}/dav/${REIMS_VM:-linux}/"
if [ "$GNOME_EXT_INSTALLED" -eq 1 ]; then
    if command -v gdbus >/dev/null 2>&1 && gdbus call --session --dest org.lemonunr.GuestClipboard --object-path /org/lemonunr/GuestClipboard --method org.lemonunr.GuestClipboard.GetDragFiles >/dev/null 2>&1; then
        echo "GNOME Wayland clipboard & drag-and-drop extension (v2) is active."
    else
        echo "Note (GNOME Wayland): Installed/updated native clipboard & drag-and-drop extension ($GNOME_EXT_UUID v2)."
        echo "  Log out and back in (or reboot the VM) once so GNOME Shell loads the updated extension."
    fi
fi
echo "Done! Drag-and-drop to Desktop, file sharing, and clipboard sync are configured."
