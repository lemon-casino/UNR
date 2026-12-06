//go:build windows

package packetbridge

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// npcapDriverPath 仅查询驱动服务，不请求管理员权限或启动、停止服务。
func npcapDriverPath() (string, error) {
	manager, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return "", err
	}
	defer windows.CloseServiceHandle(manager)
	name, _ := windows.UTF16PtrFromString("npcap")
	service, err := windows.OpenService(manager, name, windows.SERVICE_QUERY_CONFIG|windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return "", err
	}
	defer windows.CloseServiceHandle(service)
	var needed uint32
	err = windows.QueryServiceConfig(service, nil, 0, &needed)
	if !errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER) || needed == 0 || needed > 64<<10 {
		if err == nil {
			err = windows.ERROR_INVALID_DATA
		}
		return "", err
	}
	buf := make([]byte, needed)
	cfg := (*windows.QUERY_SERVICE_CONFIG)(unsafe.Pointer(&buf[0]))
	if err := windows.QueryServiceConfig(service, cfg, uint32(len(buf)), &needed); err != nil {
		return "", err
	}
	if cfg.ServiceType != windows.SERVICE_KERNEL_DRIVER || cfg.StartType == windows.SERVICE_DISABLED {
		return "", windows.ERROR_SERVICE_DISABLED
	}
	var status windows.SERVICE_STATUS
	if err := windows.QueryServiceStatus(service, &status); err != nil {
		return "", err
	}
	if status.CurrentState == windows.SERVICE_STOP_PENDING {
		return "", windows.ERROR_SERVICE_CANNOT_ACCEPT_CTRL
	}
	path, err := registry.ExpandString(windows.UTF16PtrToString(cfg.BinaryPathName))
	if err != nil {
		return "", err
	}
	path = strings.Trim(strings.TrimSpace(path), "\"")
	if path == "" {
		return "", windows.ERROR_INVALID_DATA
	}
	path = strings.TrimPrefix(path, `\??\`)
	if strings.HasPrefix(strings.ToLower(path), `\systemroot\`) {
		path = filepath.Join(os.Getenv("SystemRoot"), path[len(`\SystemRoot\`):])
	} else if !filepath.IsAbs(path) {
		path = filepath.Join(os.Getenv("SystemRoot"), path)
	}
	return path, nil
}
