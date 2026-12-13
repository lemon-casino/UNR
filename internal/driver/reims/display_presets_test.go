package reims

import "testing"

func TestResolveDisplayPreset(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"1920x1080", "1920x1080"},
		{"macbook-air-13", "1470x956"},
		{"mba13@2x", "2940x1912"},
		{"macbook-pro-14", "1512x982"},
		{"mbp14", "1512x982"},
		{"mbp14@2x", "3024x1964"},
		{"macbook-pro-14-retina", "3024x1964"},
		{"macbook-air-15", "1710x1107"},
		{"macbook-pro-16", "1728x1117"},
		{"mbp16@2x", "3456x2234"},
		{"imac-24", "2240x1260"},
		{"imac-24@2x", "4480x2520"},
		{"studio-display", "2560x1440"},
		{"5k", "5120x2880"},
		{"pro-display-xdr", "3008x1692"},
		{"6k", "6016x3384"},
	}
	for _, tc := range cases {
		if got := ResolveDisplayPreset(tc.in); got != tc.want {
			t.Errorf("ResolveDisplayPreset(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
