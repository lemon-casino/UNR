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

# Create a convenient Desktop link to ~/Lemon-Shared when a desktop directory exists.
if [ -d "$HOME/Desktop" ] && [ ! -e "$HOME/Desktop/Lemon-Shared" ]; then
    ln -s "$SHARE_DIR" "$HOME/Desktop/Lemon-Shared" 2>/dev/null || true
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
    systemctl --user import-environment WAYLAND_DISPLAY DISPLAY XDG_RUNTIME_DIR DBUS_SESSION_BUS_ADDRESS 2>/dev/null || true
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
echo "Done! Clipboard sync, drag-and-drop to Desktop, and file sharing are now active."
