//go:build dev

package cli

// InstanceID for `wails dev` builds: separate from release builds so a dev
// window neither hands itself to nor blocks an installed Lemon-UNR.
const InstanceID = "lemon-unr-9d3f6c1e-dev"
