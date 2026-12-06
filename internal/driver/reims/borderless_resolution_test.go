package reims

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBorderlessResolutionFallback(t *testing.T) {
	for _, tc := range []struct{ name, display, config, want string }{
		{"configured_single_quote", "borderless", "[display]\nresolution = '5120x2880'\n", "5120x2880"},
		{"uppercase_separator", "borderless", "[display]\nresolution = '3200X2000'\n", "3200x2000"},
		{"configured_double_quote", "borderless", "[display]\nresolution = \"3840x2160\" # comment\n", "3840x2160"},
		{"other_section_ignored", "borderless", "[network]\nresolution = '5120x2880'\n", "1920x1080"},
		{"missing", "borderless", "", "1920x1080"},
		{"explicit", "one, opening at 2560x1440", "[display]\nresolution = '5120x2880'\n", "2560x1440"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.config != "" {
				if err := os.WriteFile(filepath.Join(dir, "vm.toml"), []byte(tc.config), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			d := ParseShow("vm", "directory  "+dir+"\ndisplay  "+tc.display)
			applyBorderlessResolutionFallback(&d)
			if d.Resolution != tc.want {
				t.Fatalf("resolution = %q, want %q", d.Resolution, tc.want)
			}
		})
	}
}
