package guesttools

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestGuestAgentProxySyncScript(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		sh = "C:/Program Files/Git/bin/sh.exe"
		if _, err := os.Stat(sh); err != nil {
			t.Skip("POSIX sh is unavailable")
		}
	}
	script := `set -eu
HOME="$PWD/home"
APP_DIR="$HOME/Library/Application Support/ReimsGuestTools"
mkdir -p "$HOME" "$APP_DIR"
printf 'export PATH="$HOME/bin:$PATH"\n' > "$HOME/.zshrc"
previous_proxy_url="__unset__"
` + proxyShellHelpers + `
# 1. Enable proxy sync
sync_proxy_config '{"proxy_url":"http://10.0.2.2:19870"}'
grep -F 'export http_proxy="http://10.0.2.2:19870"' "$APP_DIR/proxy.sh" >/dev/null
grep -F '# >>> lemon-unr proxy >>>' "$HOME/.zshrc" >/dev/null
grep -F 'export PATH="$HOME/bin:$PATH"' "$HOME/.zshrc" >/dev/null

# 2. Idempotent repeat call does not duplicate block
sync_proxy_config '{"proxy_url":"http://10.0.2.2:19870"}'
count=$(grep -c '# >>> lemon-unr proxy >>>' "$HOME/.zshrc")
[ "$count" = "1" ]

# 3. Malicious / non-10.0.2.2 proxy_url is rejected and clears block
sync_proxy_config '{"proxy_url":"http://evil.example:8080;touch pwned"}'
[ ! -e "$APP_DIR/proxy.sh" ]
[ ! -e pwned ]
! grep -F '# >>> lemon-unr proxy >>>' "$HOME/.zshrc" >/dev/null

# 4. Re-enable then clean clear
sync_proxy_config '{"proxy_url":"http://10.0.2.2:19871"}'
grep -F '19871' "$APP_DIR/proxy.sh" >/dev/null
sync_proxy_config '{"proxy_url":""}'
[ ! -e "$APP_DIR/proxy.sh" ]
! grep -F '# >>> lemon-unr proxy >>>' "$HOME/.zshrc" >/dev/null
grep -F 'export PATH="$HOME/bin:$PATH"' "$HOME/.zshrc" >/dev/null
`
	cmd := exec.Command(sh, "-s")
	cmd.Dir = t.TempDir()
	cmd.Stdin = strings.NewReader(script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("proxy shell sync failed: %v\n%s", err, out)
	}
}
