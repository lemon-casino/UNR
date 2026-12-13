package reims

import "strings"

// MacDevicePreset describes an Apple Mac or external display's 1x logical
// Retina workspace and 2x physical Retina framebuffer resolution.
type MacDevicePreset struct {
	Slug     string
	Aliases  []string
	Label    string
	Logical  string
	Retina2x string
}

// MacDevicePresets lists modern Apple Silicon MacBook / iMac / Apple Display
// reference viewports.
var MacDevicePresets = []MacDevicePreset{
	{
		Slug:     "macbook-air-13",
		Aliases:  []string{"mba13", "mba-13"},
		Label:    `MacBook Air 13"`,
		Logical:  "1470x956",
		Retina2x: "2940x1912",
	},
	{
		Slug:     "macbook-pro-14",
		Aliases:  []string{"mbp14", "mbp-14"},
		Label:    `MacBook Pro 14"`,
		Logical:  "1512x982",
		Retina2x: "3024x1964",
	},
	{
		Slug:     "macbook-air-15",
		Aliases:  []string{"mba15", "mba-15"},
		Label:    `MacBook Air 15"`,
		Logical:  "1710x1107",
		Retina2x: "3420x2214",
	},
	{
		Slug:     "macbook-pro-16",
		Aliases:  []string{"mbp16", "mbp-16"},
		Label:    `MacBook Pro 16"`,
		Logical:  "1728x1117",
		Retina2x: "3456x2234",
	},
	{
		Slug:     "imac-24",
		Aliases:  []string{"imac24", "4.5k"},
		Label:    `iMac 24"`,
		Logical:  "2240x1260",
		Retina2x: "4480x2520",
	},
	{
		Slug:     "studio-display",
		Aliases:  []string{"studio"},
		Label:    "Studio Display",
		Logical:  "2560x1440",
		Retina2x: "5120x2880",
	},
	{
		Slug:     "pro-display-xdr",
		Aliases:  []string{"xdr"},
		Label:    "Pro Display XDR",
		Logical:  "3008x1692",
		Retina2x: "6016x3384",
	},
}

// ResolveDisplayPreset maps a Mac device preset slug (e.g. "mbp14" -> "1512x982",
// "mbp14@2x" / "mbp14-retina" -> "3024x1964", "5k" -> "5120x2880", "6k" -> "6016x3384")
// to its canonical WIDTHxHEIGHT string. Raw WIDTHxHEIGHT inputs are returned unchanged.
func ResolveDisplayPreset(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || reRes.MatchString(trimmed) {
		return trimmed
	}
	key := strings.ToLower(trimmed)
	switch key {
	case "1080p", "fhd":
		return "1920x1080"
	case "1440p", "qhd":
		return "2560x1440"
	case "4k", "uhd":
		return "3840x2160"
	case "5k":
		return "5120x2880"
	case "6k":
		return "6016x3384"
	}

	retina := false
	switch {
	case strings.HasSuffix(key, "@2x"):
		retina = true
		key = strings.TrimSuffix(key, "@2x")
	case strings.HasSuffix(key, "-retina"):
		retina = true
		key = strings.TrimSuffix(key, "-retina")
	case strings.HasSuffix(key, "-hidpi"):
		retina = true
		key = strings.TrimSuffix(key, "-hidpi")
	}

	for _, p := range MacDevicePresets {
		match := key == p.Slug
		if !match {
			for _, a := range p.Aliases {
				if key == a {
					match = true
					break
				}
			}
		}
		if match {
			if retina {
				return p.Retina2x
			}
			return p.Logical
		}
	}
	return trimmed
}
