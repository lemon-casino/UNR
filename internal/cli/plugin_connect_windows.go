//go:build windows

package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/lemon-casino/UNR/internal/control"
	"github.com/lemon-casino/UNR/internal/mcp"
)

func cmdMCP(args []string) error {
	if len(args) > 0 {
		switch strings.ToLower(strings.TrimSpace(args[0])) {
		case "config":
			return printMCPStdioConfig(args[1:])
		case "install-lcode":
			return installMCPToLCodeCLI()
		case "help", "-h", "--help":
			fmt.Println("Usage:")
			fmt.Println("  lemon-unr mcp                                Connect stdio MCP client to Lemon-UNR MCP service")
			fmt.Println("  lemon-unr mcp config [--client lcode|other]  Print ready-to-paste stdio MCP client JSON config")
			fmt.Println("  lemon-unr mcp install-lcode                  Write Lemon-UNR MCP config into LCode (~/.lcode/cli/config.json)")
			return nil
		default:
			return fmt.Errorf("usage: lemon-unr mcp [config [--client lcode|other] | install-lcode]")
		}
	}
	return pluginConnect([]string{"builtin.mcp", "mcp"})
}

func printMCPStdioConfig(args []string) error {
	fs := flag.NewFlagSet("mcp config", flag.ContinueOnError)
	client := fs.String("client", "lcode", "Target client format: lcode (default) or standard")
	if err := fs.Parse(args); err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil || strings.TrimSpace(exe) == "" {
		exe = "lemon-unr.exe"
	} else {
		exe = filepath.Clean(exe)
	}
	switch strings.ToLower(strings.TrimSpace(*client)) {
	case "", "lcode":
		snippet, err := mcp.BuildLCodeConfigSnippet(mcp.LCodeStdioServerName, mcp.BuildLCodeStdioServerEntry(exe))
		if err != nil {
			return err
		}
		fmt.Println(snippet)
		return nil
	case "standard", "other", "claude", "cursor", "codex", "antigravity":
		cfg := map[string]any{
			"mcpServers": map[string]any{
				"lemon-unr": map[string]any{
					"command": exe,
					"args":    []string{"mcp"},
				},
			},
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(cfg)
	default:
		return fmt.Errorf("unknown --client %q (expected lcode or standard)", *client)
	}
}

func installMCPToLCodeCLI() error {
	exe, err := os.Executable()
	if err != nil || strings.TrimSpace(exe) == "" {
		return errors.New("could not determine Lemon-UNR executable path")
	}
	cfgPath, err := mcp.ResolveLCodeConfigPath()
	if err != nil {
		return err
	}
	if err := mcp.InstallToLCodeConfig(cfgPath, mcp.LCodeStdioServerName, mcp.BuildLCodeStdioServerEntry(filepath.Clean(exe))); err != nil {
		return err
	}
	fmt.Printf("Installed Lemon-UNR MCP (%s) into LCode config: %s\n", mcp.LCodeStdioServerName, cfgPath)
	return nil
}

func pluginConnect(args []string) error {
	if len(args) != 2 || strings.TrimSpace(args[0]) == "" || strings.TrimSpace(args[1]) == "" {
		return errors.New("usage: lemon-unr plugin connect <plugin-id> <channel>")
	}
	pluginID, channel := strings.TrimSpace(args[0]), strings.TrimSpace(args[1])
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	conn, err := control.Dial(ctx)
	if err != nil {
		if startErr := spawnWindow([]string{"--background"}); startErr != nil {
			return fmt.Errorf("connect to Lemon-UNR desktop: %w", err)
		}
		conn, err = waitForPluginControl(ctx)
		if err != nil {
			return fmt.Errorf("connect to Lemon-UNR desktop: %w", err)
		}
	}
	defer conn.Close()
	go func() {
		<-ctx.Done()
		_ = conn.Close()
	}()

	encoder := json.NewEncoder(conn)
	stdinDone := make(chan error, 1)
	go func() {
		defer conn.Close()
		scanner := bufio.NewScanner(os.Stdin)
		scanner.Buffer(make([]byte, 64*1024), control.MaxFrameBytes)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			message := json.RawMessage(line)
			if !json.Valid(message) {
				stdinDone <- errors.New("MCP input line is not valid JSON")
				return
			}
			if err := encoder.Encode(control.Request{PluginID: pluginID, Channel: channel, Message: message}); err != nil {
				stdinDone <- err
				return
			}
		}
		stdinDone <- scanner.Err()
		_ = conn.Close()
	}()

	responseScanner := bufio.NewScanner(conn)
	responseScanner.Buffer(make([]byte, 64*1024), control.MaxFrameBytes)
	for responseScanner.Scan() {
		var response control.Response
		if err := json.Unmarshal(responseScanner.Bytes(), &response); err != nil {
			return fmt.Errorf("decode host control response: %w", err)
		}
		if response.Error != "" {
			return errors.New(response.Error)
		}
		if len(response.Message) > 0 && string(response.Message) != "null" {
			if _, err := os.Stdout.Write(response.Message); err != nil {
				return err
			}
			if _, err := os.Stdout.Write([]byte{'\n'}); err != nil {
				return err
			}
		}
	}
	if err := responseScanner.Err(); err != nil {
		stdinTimer := time.NewTimer(250 * time.Millisecond)
		defer stdinTimer.Stop()
		select {
		case stdinErr := <-stdinDone:
			if stdinErr != nil && !errors.Is(stdinErr, context.Canceled) {
				if ctx.Err() != nil {
					return nil
				}
				return stdinErr
			}
			return nil
		case <-stdinTimer.C:
		case <-ctx.Done():
			return nil
		}
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	return nil
}

func waitForPluginControl(ctx context.Context) (net.Conn, error) {
	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()
	var lastErr error
	for {
		conn, err := control.Dial(ctx)
		if err == nil {
			return conn, nil
		}
		lastErr = err
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-deadline.C:
			return nil, lastErr
		case <-ticker.C:
		}
	}
}
