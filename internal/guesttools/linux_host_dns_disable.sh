#!/bin/sh
set -eu

DROPIN_FILE="/etc/systemd/resolved.conf.d/90-lemon-host-dns.conf"

echo "=== Lemon-UNR Linux Host DNS Proxy Removal ==="

if [ -f "$DROPIN_FILE" ]; then
    sudo rm -f "$DROPIN_FILE"
    if command -v systemctl >/dev/null 2>&1 && systemctl is-active --quiet systemd-resolved 2>/dev/null; then
        sudo systemctl restart systemd-resolved
    fi
    echo "OK: Removed $DROPIN_FILE and restored default Linux DNS resolution."
else
    echo "Host DNS drop-in ($DROPIN_FILE) is already absent."
fi
