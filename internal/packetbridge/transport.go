package packetbridge

import (
	"strings"

	"github.com/lemon-casino/UNR/internal/networkmsg"
)

// RequireUnixEndpoint 禁止通过 TCP 恢复旧通道，包括同时残留路径和端口的混合配置。
func RequireUnixEndpoint(socketPath string, legacyPort int) error {
	if strings.TrimSpace(socketPath) == "" || legacyPort != 0 {
		return networkmsg.Error("legacy_transport", nil)
	}
	return nil
}
