package runtime

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lemon-casino/UNR/internal/config"
)

func TestBuildChildEnvRedirectsTemp(t *testing.T) {
	root := t.TempDir()
	cfg := &config.Config{DataRoot: root}
	rt := Installed{
		Dir: filepath.Join(root, "runtimes", "3731afd"),
	}

	t.Setenv("TEMP", `C:\Users\中文用户\AppData\Local\Temp`)
	t.Setenv("TMP", `C:\Users\中文用户\AppData\Local\Temp`)
	t.Setenv("TMPDIR", `C:\Users\中文用户\AppData\Local\Temp`)

	env := BuildChildEnv(cfg, rt)
	wantTmp := cfg.TempDir()

	if info, err := os.Stat(wantTmp); err != nil || !info.IsDir() {
		t.Fatalf("expected TempDir %q to exist: err=%v", wantTmp, err)
	}

	counts := map[string]int{}
	values := map[string]string{}
	for _, kv := range env {
		idx := strings.IndexByte(kv, '=')
		if idx <= 0 {
			continue
		}
		k := strings.ToUpper(kv[:idx])
		v := kv[idx+1:]
		if k == "TEMP" || k == "TMP" || k == "TMPDIR" {
			counts[k]++
			values[k] = v
		}
	}

	for _, key := range []string{"TEMP", "TMP", "TMPDIR"} {
		if counts[key] != 1 {
			t.Errorf("%s appeared %d times in child env, want 1", key, counts[key])
		}
		if values[key] != wantTmp {
			t.Errorf("%s = %q, want %q", key, values[key], wantTmp)
		}
	}
}

func TestShaderCacheDefaultsRespectExplicitOverrides(t *testing.T) {
	root := t.TempDir()
	cfg := &config.Config{DataRoot: root}
	rt := Installed{Dir: filepath.Join(root, "runtimes", "245b413")}

	// Clear host shader env vars, then explicitly override one NVIDIA key.
	for _, k := range []string{
		"__GL_SHADER_DISK_CACHE",
		"__GL_SHADER_DISK_CACHE_PATH",
		"__GL_SHADER_DISK_CACHE_SIZE",
		"__GL_SHADER_DISK_CACHE_SKIP_CLEANUP",
		"MESA_SHADER_CACHE_DIR",
		"MESA_SHADER_CACHE_MAX_SIZE",
		"MESA_SHADER_CACHE_DISABLE",
	} {
		t.Setenv(k, "")
		_ = os.Unsetenv(k)
	}
	t.Setenv("__GL_SHADER_DISK_CACHE_SIZE", "1073741824")

	parse := func(env []string) map[string]string {
		m := map[string]string{}
		for _, kv := range env {
			if k, v, ok := strings.Cut(kv, "="); ok {
				m[strings.ToUpper(k)] = v
			}
		}
		return m
	}

	child := parse(BuildChildEnv(cfg, rt))
	wantNvidia := filepath.Join(cfg.XDGCacheDir(), "shader-cache", "nvidia")
	wantMesa := filepath.Join(cfg.XDGCacheDir(), "shader-cache", "mesa")
	if child["__GL_SHADER_DISK_CACHE_PATH"] != wantNvidia {
		t.Fatalf("__GL_SHADER_DISK_CACHE_PATH = %q, want %q", child["__GL_SHADER_DISK_CACHE_PATH"], wantNvidia)
	}
	if child["MESA_SHADER_CACHE_DIR"] != wantMesa || child["MESA_SHADER_CACHE_MAX_SIZE"] != "4G" {
		t.Fatalf("unexpected Mesa shader cache defaults: %+v", child)
	}
	if child["__GL_SHADER_DISK_CACHE_SIZE"] != "1073741824" {
		t.Fatalf("explicit user env __GL_SHADER_DISK_CACHE_SIZE was clobbered: got %q", child["__GL_SHADER_DISK_CACHE_SIZE"])
	}

	qemuEnv := parse(BuildQemuChildEnv(cfg, rt, map[string]string{"MESA_SHADER_CACHE_MAX_SIZE": "8G"}))
	if qemuEnv["MESA_SHADER_CACHE_MAX_SIZE"] != "8G" {
		t.Fatalf("extra override MESA_SHADER_CACHE_MAX_SIZE = %q, want 8G", qemuEnv["MESA_SHADER_CACHE_MAX_SIZE"])
	}
}

func TestVirglRenderServerPathIfPresent(t *testing.T) {
	rtDir := t.TempDir()
	if got := virglRenderServerPathIfPresent(rtDir, "linux"); got != "" {
		t.Fatalf("missing binary returned %q, want empty", got)
	}
	libexecDir := filepath.Join(rtDir, "qemu", "libexec")
	if err := os.MkdirAll(libexecDir, 0o755); err != nil {
		t.Fatal(err)
	}
	srvPath := filepath.Join(libexecDir, "virgl_render_server")
	if err := os.WriteFile(srvPath, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := virglRenderServerPathIfPresent(rtDir, "linux"); got != srvPath {
		t.Fatalf("virglRenderServerPathIfPresent(linux) = %q, want %q", got, srvPath)
	}
	if got := virglRenderServerPathIfPresent(rtDir, "windows"); got != "" {
		t.Fatalf("virglRenderServerPathIfPresent(windows) = %q, want empty", got)
	}
}
