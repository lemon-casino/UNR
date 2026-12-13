package host

import (
	"regexp"
	"strings"
)

var (
	reLogMac      = regexp.MustCompile(`(?i)\b(mac(?:_?address)?[\s:=]+)["']?[0-9a-f]{2}(?:[:-][0-9a-f]{2}){5}["']?`)
	reLogSerialKV = regexp.MustCompile(`(?i)\b((?:system)?serial(?:_?number)?\s*[:=]\s*|mlb\s*[:=]\s*|(?:sm|system[_-]?)?uuid\s*[:=]\s*|rom\s*[:=]\s*)["']?[A-Za-z0-9-]{8,}["']?`)
	reLogSerialSp = regexp.MustCompile(`(?i)\b(serial\s+(?:is\s+)?)["']?(?-i:[A-Z0-9]{8,})["']?`)
	reLogOSK      = regexp.MustCompile(`(?i)\b(osk\s*[:=]\s*)(?:"[^"]*"|'[^']*'|[^\s,"']+)`)
	reLogBearer   = regexp.MustCompile(`(?i)((?:Bearer|Basic|Authorization:\s*token)\s+)[A-Za-z0-9._~+/=-]{16,}`)
	reLogTokenKV  = regexp.MustCompile(`(?i)((?:REIMS_TOKEN|GITHUB_TOKEN|access_token|auth_token|token|"token")\s*[:=]\s*["']?)[A-Za-z0-9._~+/-]{16,}(["']?)`)
)

// RedactLogLine removes MAC addresses, SMBIOS serial numbers / UUIDs / ROMs,
// SMC OSK keys, and Guest Tools Bearer tokens before lines are emitted or exported.
func RedactLogLine(line string) string {
	line = reLogMac.ReplaceAllString(line, "${1}[redacted]")
	line = reLogSerialKV.ReplaceAllString(line, "${1}[redacted]")
	line = reLogSerialSp.ReplaceAllString(line, "${1}[redacted]")
	line = reLogOSK.ReplaceAllString(line, "${1}[redacted]")
	line = reLogBearer.ReplaceAllString(line, "${1}[redacted]")
	line = reLogTokenKV.ReplaceAllString(line, "${1}[redacted]${2}")
	return line
}

// RedactText applies RedactLogLine across a multi-line log or JSON text block.
func RedactText(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = RedactLogLine(l)
	}
	return strings.Join(lines, "\n")
}
