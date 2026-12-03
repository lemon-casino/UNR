package app

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/lemon-casino/UNR/internal/control"
	"github.com/lemon-casino/UNR/internal/plugin"
)

const builtinMCPPluginID = "builtin.mcp"

func (a *App) startPluginControlServer() {
	a.mu.Lock()
	if a.ctx == nil || a.pluginMgr == nil || a.controlServer != nil {
		a.mu.Unlock()
		return
	}
	a.mu.Unlock()

	server, err := control.Listen(func(ctx context.Context, pluginID, channel string, message json.RawMessage) (json.RawMessage, error) {
		a.mu.Lock()
		mgr := a.pluginMgr
		a.mu.Unlock()
		if mgr == nil {
			return nil, errors.New("plugin manager is not ready")
		}
		resolvedID := resolveControlPluginID(mgr, pluginID)
		return mgr.ChannelMessage(ctx, resolvedID, channel, message)
	})
	if err != nil {
		a.emitLog("plugin", "Could not open local plugin control channel: "+err.Error())
		return
	}

	a.mu.Lock()
	if a.ctx == nil || a.pluginMgr == nil || a.controlServer != nil {
		a.mu.Unlock()
		_ = server.Close()
		return
	}
	a.controlServer = server
	a.mu.Unlock()
}

func (a *App) stopPluginControlServer() {
	a.mu.Lock()
	server := a.controlServer
	a.controlServer = nil
	a.mu.Unlock()
	if server != nil {
		_ = server.Close()
	}
}

// resolveControlPluginID maps friendly aliases (lemon-unr.mcp / mcp) and
// legacy reims.agent references (when external reims.agent is not installed)
// onto the built-in Lemon-UNR MCP service.
func resolveControlPluginID(mgr *plugin.Manager, pluginID string) string {
	id := strings.TrimSpace(pluginID)
	switch id {
	case "", "mcp", "lemon-unr.mcp", "lemon.mcp", builtinMCPPluginID:
		return builtinMCPPluginID
	case "reims.agent":
		if mgr != nil {
			if _, installed := mgr.Registry().ManifestOf("reims.agent"); installed {
				return "reims.agent"
			}
		}
		return builtinMCPPluginID
	default:
		return id
	}
}
