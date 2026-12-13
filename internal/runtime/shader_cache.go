package runtime

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/lemon-casino/UNR/internal/config"
)

// DefaultShaderCacheMaxBytes caps persistent host Vulkan/OpenGL shader disk
// caches at 4 GiB so compiled metal2vulkan / VirGL / Venus pipelines survive
// across VM reboots without unbounded disk growth.
const (
	DefaultShaderCacheMaxBytes = "4294967296"
	DefaultMesaShaderCacheSize = "4G"
)

// ShaderCacheDefaults prepares <DataRoot>/cache/shader-cache/{nvidia,mesa}
// (avoiding non-ASCII %LOCALAPPDATA% paths on Windows) and returns default
// NVIDIA & Mesa/RADV/ANV persistent shader disk cache environment variables.
// Callers only apply keys that are not already explicitly set in the user or
// per-VM environment.
func ShaderCacheDefaults(cfg *config.Config) map[string]string {
	if cfg == nil || strings.TrimSpace(cfg.DataRoot) == "" {
		return nil
	}
	base := filepath.Join(cfg.XDGCacheDir(), "shader-cache")
	nvidiaDir := filepath.Join(base, "nvidia")
	mesaDir := filepath.Join(base, "mesa")
	_ = os.MkdirAll(nvidiaDir, 0o700)
	_ = os.MkdirAll(mesaDir, 0o700)
	return map[string]string{
		"__GL_SHADER_DISK_CACHE":              "1",
		"__GL_SHADER_DISK_CACHE_PATH":         nvidiaDir,
		"__GL_SHADER_DISK_CACHE_SIZE":         DefaultShaderCacheMaxBytes,
		"__GL_SHADER_DISK_CACHE_SKIP_CLEANUP": "1",
		"MESA_SHADER_CACHE_DIR":               mesaDir,
		"MESA_SHADER_CACHE_MAX_SIZE":          DefaultMesaShaderCacheSize,
		"MESA_SHADER_CACHE_DISABLE":           "false",
	}
}
