//go:build !dev

package cli

// InstanceID names the desktop window's single-instance lock (Wails
// options.SingleInstanceLock). Command-line mode finds a running window by
// the same name to hand `vm start` to it.
const InstanceID = "lemon-unr-9d3f6c1e"
