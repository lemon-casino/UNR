package guesttools

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestGuestAgentDnDShellScriptSyntaxAndDedup(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		sh = "C:/Program Files/Git/bin/sh.exe"
		if _, err := os.Stat(sh); err != nil {
			t.Skip("POSIX sh is unavailable")
		}
	}

	// Verify full generated agent & install scripts pass POSIX sh syntax check.
	for name, body := range map[string][]byte{
		"guest-tools.sh":            GuestAgentScript(),
		"Install-Reims-Tools.command": GuestInstallScript(),
	} {
		cmd := exec.Command(sh, "-n")
		cmd.Stdin = strings.NewReader(string(body))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s failed sh -n syntax check: %v\n%s", name, err, out)
		}
	}

	// Test unique_desktop_dest collision handling for files, folders, and spaces.
	script := `set -eu
HOME="$PWD/home"
mkdir -p "$HOME/Desktop"
` + dndShellHelpers + `
d1=$(unique_desktop_dest "report.pdf" 0)
[ "$d1" = "$HOME/Desktop/report.pdf" ]
: > "$HOME/Desktop/report.pdf"

d2=$(unique_desktop_dest "report.pdf" 0)
[ "$d2" = "$HOME/Desktop/report (2).pdf" ]
: > "$HOME/Desktop/report (2).pdf"

d3=$(unique_desktop_dest "report.pdf" 0)
[ "$d3" = "$HOME/Desktop/report (3).pdf" ]

mkdir -p "$HOME/Desktop/My Project.app"
f2=$(unique_desktop_dest "My Project.app" 1)
[ "$f2" = "$HOME/Desktop/My Project.app (2)" ]
`
	cmd := exec.Command(sh, "-s")
	cmd.Dir = t.TempDir()
	cmd.Stdin = strings.NewReader(script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("unique_desktop_dest test failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(GuestAgentScript()), "isNilObj") {
		t.Fatal("read_mac_drag_pasteboard must guard ObjC nil proxies in JXA")
	}
	if !strings.Contains(string(GuestAgentScript()), `set -- "$@" -C "$dir" "./$base"`) {
		t.Fatal("dnd_out_loop tar args must prefix ./$base")
	}
}
