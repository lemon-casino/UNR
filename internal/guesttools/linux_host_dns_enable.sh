#!/bin/sh
set -eu

DROPIN_DIR="/etc/systemd/resolved.conf.d"
DROPIN_FILE="$DROPIN_DIR/90-lemon-host-dns.conf"

echo "=== Lemon-UNR Linux Host DNS Proxy Setup ==="

if ! command -v systemctl >/dev/null 2>&1 || ! systemctl is-active --quiet systemd-resolved 2>/dev/null; then
    echo "Warning: systemd-resolved is not active on this system."
    echo "Lemon-UNR Guest Tools runs a local Host DNS forwarder on 127.0.0.1:15353."
    echo "Configure your resolver manually to forward DNS queries to 127.0.0.1:15353."
    exit 1
fi

sudo mkdir -p "$DROPIN_DIR"
sudo tee "$DROPIN_FILE" >/dev/null <<'EOF'
# Managed by Lemon-UNR Linux Guest Tools (do not edit manually)
[Resolve]
DNS=127.0.0.1:15353
Domains=~.
DNSStubListener=yes
EOF

sudo systemctl restart systemd-resolved
echo "OK: systemd-resolved now forwards DNS queries through Lemon-UNR Host DNS (127.0.0.1:15353)."
