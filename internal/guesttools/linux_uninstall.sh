#!/bin/sh
set -eu

APP_DIR="$HOME/.local/share/lemon-guest-tools"
UNIT_FILE="$HOME/.config/systemd/user/lemon-guest-agent.service"
GNOME_EXT_UUID="lemon-clipboard@lemon-unr.local"
GNOME_EXT_DIR="$HOME/.local/share/gnome-shell/extensions/$GNOME_EXT_UUID"

if command -v systemctl >/dev/null 2>&1 && systemctl --user show-environment >/dev/null 2>&1; then
    systemctl --user disable --now lemon-guest-agent.service 2>/dev/null || true
    rm -f "$UNIT_FILE"
    systemctl --user daemon-reload 2>/dev/null || true
fi

if command -v gnome-extensions >/dev/null 2>&1; then
    gnome-extensions disable "$GNOME_EXT_UUID" 2>/dev/null || true
fi
rm -rf "$GNOME_EXT_DIR"

pkill -f "$APP_DIR/lemon-guest-agent.py" 2>/dev/null || true

# Clean up managed shell proxy hook blocks and GTK bookmarks.
for rc in "$HOME/.profile" "$HOME/.bashrc" "$HOME/.zshrc"; do
    if [ -f "$rc" ] && grep -q ">>> lemon-guest-tools proxy >>>" "$rc" 2>/dev/null; then
        python3 - "$rc" <<'PYEOF' 2>/dev/null || true
import pathlib, re, sys
p = pathlib.Path(sys.argv[1])
txt = p.read_text(encoding="utf-8", errors="replace")
cleaned = re.sub(r"\n?# >>> lemon-guest-tools proxy >>>.*?# <<< lemon-guest-tools proxy <<<\n?", "\n", txt, flags=re.S)
p.write_text(cleaned, encoding="utf-8")
PYEOF
    fi
done

BOOKMARKS="$HOME/.config/gtk-3.0/bookmarks"
if [ -f "$BOOKMARKS" ]; then
    grep -v ' \[Lemon-UNR\]$' "$BOOKMARKS" > "$BOOKMARKS.tmp" 2>/dev/null || : > "$BOOKMARKS.tmp"
    mv "$BOOKMARKS.tmp" "$BOOKMARKS"
fi

rm -rf "$APP_DIR"
if [ -f "/etc/systemd/resolved.conf.d/90-lemon-host-dns.conf" ]; then
    echo "Note: /etc/systemd/resolved.conf.d/90-lemon-host-dns.conf is still present; remove it with sudo if you want default DNS."
fi
echo "Lemon-UNR Linux Guest Tools removed. ~/Lemon-Shared files were preserved."
