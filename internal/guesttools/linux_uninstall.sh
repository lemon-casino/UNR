#!/bin/sh
set -eu

APP_DIR="$HOME/.local/share/lemon-guest-tools"
UNIT_FILE="$HOME/.config/systemd/user/lemon-guest-agent.service"

if command -v systemctl >/dev/null 2>&1 && systemctl --user show-environment >/dev/null 2>&1; then
    systemctl --user disable --now lemon-guest-agent.service 2>/dev/null || true
    rm -f "$UNIT_FILE"
    systemctl --user daemon-reload 2>/dev/null || true
fi

pkill -f "$APP_DIR/lemon-guest-agent.py" 2>/dev/null || true
rm -rf "$APP_DIR"
echo "Lemon-UNR Linux Guest Tools removed. ~/Lemon-Shared files were preserved."
