//go:build !windows

package cli

import "errors"

func cmdMCP([]string) error {
	return errors.New("MCP control channel requires Windows")
}

func pluginConnect([]string) error {
	return errors.New("plugin connect requires Windows")
}
