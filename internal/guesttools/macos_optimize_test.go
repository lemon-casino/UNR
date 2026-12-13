package guesttools

import (
	"bytes"
	"io"
	"strings"
	"testing"
)

func TestToolsDiskFilesIncludesMacOSPerformanceScripts(t *testing.T) {
	files := ToolsDiskFiles(VMConfig{
		VMName: "macos-dev",
		Port:   49152,
		Token:  "test-token",
	})

	found := map[string]string{}
	for _, f := range files {
		if f.Name != "Optimize-macOS-VM.command" && f.Name != "Restore-macOS-Defaults.command" {
			continue
		}
		if f.Mode != 0o100755 {
			t.Fatalf("%s mode = %o, want 0100755", f.Name, f.Mode)
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("open %s: %v", f.Name, err)
		}
		data, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatalf("read %s: %v", f.Name, err)
		}
		if bytes.Contains(data, []byte("\r\n")) {
			t.Fatalf("%s contains CRLF line endings", f.Name)
		}
		found[f.Name] = string(data)
	}

	opt, ok := found["Optimize-macOS-VM.command"]
	if !ok {
		t.Fatal("Optimize-macOS-VM.command missing from ToolsDiskFiles")
	}
	for _, needle := range []string{
		"#!/bin/sh",
		"--minimal-ui",
		"mdutil -a -i off",
		"launchctl disable",
		"com.apple.photoanalysisd",
		"IDEBuildOperationMaxNumberOfConcurrentCompileTasks",
		"$HOME/.local/state/lemon-unr",
	} {
		if !strings.Contains(opt, needle) {
			t.Errorf("Optimize-macOS-VM.command missing %q", needle)
		}
	}
	if strings.Contains(opt, "/System/Library") {
		t.Error("Optimize-macOS-VM.command must remain SIP-safe and never touch /System/Library")
	}

	rest, ok := found["Restore-macOS-Defaults.command"]
	if !ok {
		t.Fatal("Restore-macOS-Defaults.command missing from ToolsDiskFiles")
	}
	for _, needle := range []string{
		"#!/bin/sh",
		"launchctl enable",
		"mdutil -a -i on",
		"minimal-ui.state",
	} {
		if !strings.Contains(rest, needle) {
			t.Errorf("Restore-macOS-Defaults.command missing %q", needle)
		}
	}
}
