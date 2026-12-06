package reims

import "github.com/lemon-casino/UNR/internal/host"

// RedactLogLine removes MAC addresses, SMBIOS serial numbers / UUIDs / ROMs,
// SMC OSK keys, and Guest Tools Bearer tokens before lines are emitted or exported.
func RedactLogLine(line string) string {
	return host.RedactLogLine(line)
}

// RedactText applies RedactLogLine across a multi-line log or JSON text block.
func RedactText(s string) string {
	return host.RedactText(s)
}
