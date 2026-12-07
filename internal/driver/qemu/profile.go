// Package qemu implements the unified built-in QEMU + VirtIO-GPU guest driver
// engine for non-macOS operating systems (Linux, and future Android / Windows
// OS profiles). QEMU runs exclusively as an isolated subprocess from the
// `qemu-virtio` portable runtime.
package qemu

import (
	"github.com/lemon-casino/UNR/internal/driver"
	"github.com/lemon-casino/UNR/internal/plugin"
	rt "github.com/lemon-casino/UNR/internal/runtime"
)

// OSProfile parameterizes the unified QEMU driver engine for a guest OS family.
type OSProfile struct {
	DriverID          string
	OSKind            string
	DisplayName       plugin.LocalizedText
	RuntimeKind       string
	RuntimeAPIRange   string
	Capabilities      []string
	DefaultCPUs       int
	DefaultMemory     string
	DefaultDiskSize   string
	DefaultFirmware   string // "uefi" | "bios"
	DefaultGraphics   string // "venus" | "virgl" | "safe2d"
	DefaultHostMem    string // e.g. "4G"
	DefaultNetwork    bool
	DefaultAudio      bool
	DefaultClipboard  bool
	SupportsCloudInit bool
	UseVirtioTablet   bool
	SupportsSSH       bool
	SupportsADB       bool
	DefaultADBPort    int
	CreateSchemaFn    func() *plugin.SettingsSchema
	SettingsSchemaFn  func() *plugin.SettingsSchema
}

// LinuxProfile returns the built-in OS profile for x86-64 Linux guests
// (Fedora, Ubuntu, Debian, Arch, etc.) with VirtIO-GPU Venus + VirGL.
func LinuxProfile() OSProfile {
	return OSProfile{
		DriverID:        driver.BuiltinQemuLinuxDriverID,
		OSKind:          "linux",
		DisplayName:     plugin.LocalizedText{ZhCN: "Linux (VirtIO-GPU)", EnUS: "Linux (VirtIO-GPU)"},
		RuntimeKind:     rt.KindQemuVirtio,
		RuntimeAPIRange: "^1.0.0",
		Capabilities: []string{
			driver.CapSnapshot,
			driver.CapCowClone,
			driver.CapResize,
			driver.CapQMP,
			driver.CapSSH,
			driver.CapAffinity,
			driver.CapCloudInit,
			driver.CapUEFIISO,
			driver.CapVirtioGPU,
			driver.CapClipboard,
			driver.CapGuestTools,
		},
		DefaultCPUs:       4,
		DefaultMemory:     "4G",
		DefaultDiskSize:   "40G",
		DefaultFirmware:   "uefi",
		DefaultGraphics:   "venus",
		DefaultHostMem:    "4G",
		DefaultNetwork:    true,
		DefaultAudio:      true,
		DefaultClipboard:  true,
		SupportsCloudInit: true,
		UseVirtioTablet:   false,
		SupportsSSH:       true,
		SupportsADB:       false,
		DefaultADBPort:    0,
		CreateSchemaFn:    linuxCreateSchema,
		SettingsSchemaFn:  linuxSettingsSchema,
	}
}

// AndroidProfile returns the built-in OS profile for x86-64 Android guests
// (Bliss OS, Android-x86, AOSP x86-64) with VirGL OpenGL ES 3.2 default
// graphics, virtio-tablet touch/absolute pointer, and ADB TCP forwarding.
func AndroidProfile() OSProfile {
	return OSProfile{
		DriverID:        driver.BuiltinQemuAndroidDriverID,
		OSKind:          "android",
		DisplayName:     plugin.LocalizedText{ZhCN: "Android (x86-64)", EnUS: "Android (x86-64)"},
		RuntimeKind:     rt.KindQemuVirtio,
		RuntimeAPIRange: "^1.0.0",
		Capabilities: []string{
			driver.CapSnapshot,
			driver.CapCowClone,
			driver.CapResize,
			driver.CapQMP,
			driver.CapADB,
			driver.CapAffinity,
			driver.CapUEFIISO,
			driver.CapVirtioGPU,
			driver.CapClipboard,
		},
		DefaultCPUs:       4,
		DefaultMemory:     "4G",
		DefaultDiskSize:   "32G",
		DefaultFirmware:   "uefi",
		DefaultGraphics:   "virgl",
		DefaultHostMem:    "4G",
		DefaultNetwork:    true,
		DefaultAudio:      true,
		DefaultClipboard:  true,
		SupportsCloudInit: false,
		UseVirtioTablet:   true,
		SupportsSSH:       false,
		SupportsADB:       true,
		DefaultADBPort:    5555,
		CreateSchemaFn:    androidCreateSchema,
		SettingsSchemaFn:  androidSettingsSchema,
	}
}

func ptrFloat(v float64) *float64 { return &v }

func linuxCreateSchema() *plugin.SettingsSchema {
	return &plugin.SettingsSchema{
		Title: plugin.LocalizedText{ZhCN: "新建 Linux 虚拟机", EnUS: "New Linux VM"},
		Scope: "vm",
		Order: []string{
			"cpus", "memory", "disk_size", "disk_cache",
			"firmware", "graphics", "hostmem", "resolution", "displays", "borderless",
			"iso_path", "cloud_image",
			"ssh_port", "cloud_init_user", "cloud_init_password", "cloud_init_ssh_key",
			"extra_args",
		},
		Properties: map[string]plugin.SettingProperty{
			"cpus": {
				Type:    "integer",
				Title:   plugin.LocalizedText{ZhCN: "CPU 核心数", EnUS: "CPU cores"},
				Default: 4,
				Minimum: ptrFloat(1),
				Maximum: ptrFloat(64),
			},
			"memory": {
				Type:    "string",
				Title:   plugin.LocalizedText{ZhCN: "内存大小", EnUS: "Memory"},
				Default: "4G",
				Description: plugin.LocalizedText{
					ZhCN: "例如 4G、6G、8G（至少 512M）",
					EnUS: "e.g. 4G, 6G, 8G (minimum 512M)",
				},
			},
			"disk_size": {
				Type:    "string",
				Title:   plugin.LocalizedText{ZhCN: "系统盘容量", EnUS: "Disk size"},
				Default: "40G",
				Description: plugin.LocalizedText{
					ZhCN: "精简配置 qcow2 磁盘，按实际写入占用宿主空间（例如 40G、80G）",
					EnUS: "Thin-provisioned qcow2 disk; grows on demand (e.g. 40G, 80G)",
				},
			},
			"disk_cache": {
				Type:    "string",
				Title:   plugin.LocalizedText{ZhCN: "磁盘缓存策略", EnUS: "Disk cache mode"},
				Default: "default",
				Enum:    []string{"default", "writeback", "none", "unsafe"},
				EnumLabels: []plugin.LocalizedText{
					{ZhCN: "默认（推荐）", EnUS: "Default (recommended)"},
					{ZhCN: "回写缓存（writeback）", EnUS: "Writeback"},
					{ZhCN: "直通 I/O（none + native AIO）", EnUS: "Direct I/O (none + native AIO)"},
					{ZhCN: "高性能非安全（unsafe，仅装机/临时）", EnUS: "Unsafe (fastest, scratch only)"},
				},
			},
			"resolution": {
				Type:  "string",
				Title: plugin.LocalizedText{ZhCN: "初始分辨率（可选）", EnUS: "Initial resolution (optional)"},
				Description: plugin.LocalizedText{
					ZhCN: "留空使用默认 1280×800，或填 1920x1080 / 2560x1440",
					EnUS: "Leave empty for 1280x800, or specify e.g. 1920x1080 / 2560x1440",
				},
			},
			"displays": {
				Type:    "integer",
				Title:   plugin.LocalizedText{ZhCN: "显示器数量", EnUS: "Display outputs"},
				Default: 1,
				Minimum: ptrFloat(1),
				Maximum: ptrFloat(4),
			},
			"borderless": {
				Type:    "boolean",
				Title:   plugin.LocalizedText{ZhCN: "全屏启动", EnUS: "Launch fullscreen"},
				Default: false,
			},
			"firmware": {
				Type:    "string",
				Title:   plugin.LocalizedText{ZhCN: "固件模式", EnUS: "Firmware"},
				Default: "uefi",
				Enum:    []string{"uefi", "bios"},
				EnumLabels: []plugin.LocalizedText{
					{ZhCN: "UEFI (OVMF，推荐)", EnUS: "UEFI (OVMF, recommended)"},
					{ZhCN: "Legacy BIOS (SeaBIOS)", EnUS: "Legacy BIOS (SeaBIOS)"},
				},
			},
			"graphics": {
				Type:    "string",
				Title:   plugin.LocalizedText{ZhCN: "图形加速模式", EnUS: "Graphics acceleration"},
				Default: "venus",
				Enum:    []string{"venus", "virgl", "safe2d"},
				EnumLabels: []plugin.LocalizedText{
					{ZhCN: "Venus Vulkan + VirGL（推荐，3D/Vulkan 硬件加速）", EnUS: "Venus Vulkan + VirGL (recommended, hardware 3D/Vulkan)"},
					{ZhCN: "VirGL OpenGL（经典 3D 硬件加速）", EnUS: "VirGL OpenGL (classic hardware 3D)"},
					{ZhCN: "安全 2D（无 3D 加速，排障兼容）", EnUS: "Safe 2D (no 3D, troubleshooting)"},
				},
			},
			"hostmem": {
				Type:    "string",
				Title:   plugin.LocalizedText{ZhCN: "Venus 显存映射窗口 (hostmem)", EnUS: "Venus host memory window (hostmem)"},
				Default: "4G",
				Enum:    []string{"2G", "4G", "8G"},
				EnumLabels: []plugin.LocalizedText{
					{ZhCN: "2G", EnUS: "2G"},
					{ZhCN: "4G（推荐）", EnUS: "4G (recommended)"},
					{ZhCN: "8G", EnUS: "8G"},
				},
			},
			"iso_path": {
				Type:  "string",
				Title: plugin.LocalizedText{ZhCN: "安装镜像 ISO（可选）", EnUS: "Installer ISO (optional)"},
				Description: plugin.LocalizedText{
					ZhCN: "本地 Linux Live/安装 ISO 路径（例如 Fedora、Ubuntu、Debian）",
					EnUS: "Path to a local Linux Live/Installer ISO (Fedora, Ubuntu, Debian, etc.)",
				},
			},
			"cloud_image": {
				Type:  "string",
				Title: plugin.LocalizedText{ZhCN: "云镜像导入（可选，免安装）", EnUS: "Cloud image import (optional, skip installer)"},
				Description: plugin.LocalizedText{
					ZhCN: "本地 .qcow2/.img 云镜像路径；将自动转换并扩容至系统盘容量",
					EnUS: "Local .qcow2/.img cloud image path; converted and resized to disk size",
				},
			},
			"ssh_port": {
				Type:    "integer",
				Title:   plugin.LocalizedText{ZhCN: "SSH 端口转发（0 为关闭）", EnUS: "SSH port forward (0 = off)"},
				Default: 2222,
				Minimum: ptrFloat(0),
				Maximum: ptrFloat(65535),
				Description: plugin.LocalizedText{
					ZhCN: "映射到宿主 127.0.0.1:<端口> → 虚拟机 22 端口",
					EnUS: "Forwards host 127.0.0.1:<port> to guest port 22",
				},
			},
			"cloud_init_user": {
				Type:  "string",
				Title: plugin.LocalizedText{ZhCN: "Cloud-Init 用户名（可选）", EnUS: "Cloud-Init username (optional)"},
				Description: plugin.LocalizedText{
					ZhCN: "配合云镜像自动生成免交互 cidata.iso",
					EnUS: "Generates an automatic NoCloud cidata.iso seed for cloud images",
				},
			},
			"cloud_init_password": {
				Type:   "string",
				Title:  plugin.LocalizedText{ZhCN: "Cloud-Init 登录密码（可选）", EnUS: "Cloud-Init password (optional)"},
				Secret: true,
			},
			"cloud_init_ssh_key": {
				Type:  "string",
				Title: plugin.LocalizedText{ZhCN: "Cloud-Init SSH 公钥（可选）", EnUS: "Cloud-Init SSH public key (optional)"},
			},
			"extra_args": {
				Type:  "string",
				Title: plugin.LocalizedText{ZhCN: "自定义 QEMU 附加参数（高级）", EnUS: "Extra QEMU arguments (advanced)"},
			},
		},
	}
}

func linuxSettingsSchema() *plugin.SettingsSchema {
	return &plugin.SettingsSchema{
		Title: plugin.LocalizedText{ZhCN: "Linux 虚拟机配置", EnUS: "Linux VM Settings"},
		Scope: "vm",
		Group: "hardware",
		Order: []string{
			"cpus", "memory", "disk_cache", "firmware", "graphics", "hostmem",
			"resolution", "displays", "borderless",
			"iso_path", "network", "ssh_port", "audio", "clipboard", "extra_args",
		},
		Properties: map[string]plugin.SettingProperty{
			"cpus": {
				Type:    "integer",
				Title:   plugin.LocalizedText{ZhCN: "CPU 核心数", EnUS: "CPU cores"},
				Default: 4,
				Minimum: ptrFloat(1),
				Maximum: ptrFloat(64),
				Effect:  "next_start",
			},
			"memory": {
				Type:    "string",
				Title:   plugin.LocalizedText{ZhCN: "内存大小", EnUS: "Memory"},
				Default: "4G",
				Effect:  "next_start",
			},
			"firmware": {
				Type:    "string",
				Title:   plugin.LocalizedText{ZhCN: "固件模式", EnUS: "Firmware"},
				Default: "uefi",
				Enum:    []string{"uefi", "bios"},
				EnumLabels: []plugin.LocalizedText{
					{ZhCN: "UEFI (OVMF)", EnUS: "UEFI (OVMF)"},
					{ZhCN: "Legacy BIOS (SeaBIOS)", EnUS: "Legacy BIOS (SeaBIOS)"},
				},
				Effect: "next_start",
			},
			"graphics": {
				Type:    "string",
				Title:   plugin.LocalizedText{ZhCN: "图形加速模式", EnUS: "Graphics acceleration"},
				Default: "venus",
				Enum:    []string{"venus", "virgl", "safe2d"},
				EnumLabels: []plugin.LocalizedText{
					{ZhCN: "Venus Vulkan + VirGL", EnUS: "Venus Vulkan + VirGL"},
					{ZhCN: "VirGL OpenGL", EnUS: "VirGL OpenGL"},
					{ZhCN: "安全 2D", EnUS: "Safe 2D"},
				},
				Effect: "next_start",
			},
			"hostmem": {
				Type:    "string",
				Title:   plugin.LocalizedText{ZhCN: "Venus 显存映射窗口 (hostmem)", EnUS: "Venus host memory window (hostmem)"},
				Default: "4G",
				Enum:    []string{"2G", "4G", "8G"},
				EnumLabels: []plugin.LocalizedText{
					{ZhCN: "2G", EnUS: "2G"},
					{ZhCN: "4G", EnUS: "4G"},
					{ZhCN: "8G", EnUS: "8G"},
				},
				Effect: "next_start",
			},
			"disk_cache": {
				Type:    "string",
				Title:   plugin.LocalizedText{ZhCN: "磁盘缓存策略", EnUS: "Disk cache mode"},
				Default: "default",
				Enum:    []string{"default", "writeback", "none", "unsafe"},
				EnumLabels: []plugin.LocalizedText{
					{ZhCN: "默认", EnUS: "Default"},
					{ZhCN: "回写缓存（writeback）", EnUS: "Writeback"},
					{ZhCN: "直通 I/O（none + native AIO）", EnUS: "Direct I/O (none + native AIO)"},
					{ZhCN: "非安全缓存（unsafe）", EnUS: "Unsafe"},
				},
				Effect: "next_start",
			},
			"resolution": {
				Type:   "string",
				Title:  plugin.LocalizedText{ZhCN: "初始分辨率（留空默认）", EnUS: "Initial resolution (empty = default)"},
				Effect: "next_start",
			},
			"displays": {
				Type:    "integer",
				Title:   plugin.LocalizedText{ZhCN: "显示器数量", EnUS: "Display outputs"},
				Default: 1,
				Minimum: ptrFloat(1),
				Maximum: ptrFloat(4),
				Effect:  "next_start",
			},
			"borderless": {
				Type:    "boolean",
				Title:   plugin.LocalizedText{ZhCN: "全屏启动", EnUS: "Launch fullscreen"},
				Default: false,
				Effect:  "next_start",
			},
			"iso_path": {
				Type:   "string",
				Title:  plugin.LocalizedText{ZhCN: "挂载安装 ISO（留空即弹出，运行中支持热换）", EnUS: "Attached ISO (empty to eject; live swap supported)"},
				Effect: "live",
			},
			"network": {
				Type:    "boolean",
				Title:   plugin.LocalizedText{ZhCN: "启用 VirtIO 网络", EnUS: "Enable VirtIO network"},
				Default: true,
				Effect:  "next_start",
			},
			"ssh_port": {
				Type:    "integer",
				Title:   plugin.LocalizedText{ZhCN: "SSH 端口转发（0 为关闭）", EnUS: "SSH port forward (0 = off)"},
				Default: 2222,
				Minimum: ptrFloat(0),
				Maximum: ptrFloat(65535),
				Effect:  "next_start",
			},
			"audio": {
				Type:    "boolean",
				Title:   plugin.LocalizedText{ZhCN: "启用 VirtIO 音频", EnUS: "Enable VirtIO audio"},
				Default: true,
				Effect:  "next_start",
			},
			"clipboard": {
				Type:    "boolean",
				Title:   plugin.LocalizedText{ZhCN: "启用宿客剪贴板互通 (qemu-vdagent)", EnUS: "Enable clipboard sync (qemu-vdagent)"},
				Default: true,
				Effect:  "next_start",
			},
			"extra_args": {
				Type:   "string",
				Title:  plugin.LocalizedText{ZhCN: "自定义 QEMU 附加参数", EnUS: "Extra QEMU arguments"},
				Effect: "next_start",
			},
		},
	}
}

func androidCreateSchema() *plugin.SettingsSchema {
	return &plugin.SettingsSchema{
		Title: plugin.LocalizedText{ZhCN: "新建 Android 虚拟机", EnUS: "New Android VM"},
		Scope: "vm",
		Order: []string{
			"cpus", "memory", "disk_size", "disk_cache",
			"firmware", "graphics", "hostmem", "resolution", "displays", "borderless",
			"iso_path", "adb_port", "extra_args",
		},
		Properties: map[string]plugin.SettingProperty{
			"cpus": {
				Type:    "integer",
				Title:   plugin.LocalizedText{ZhCN: "CPU 核心数", EnUS: "CPU cores"},
				Default: 4,
				Minimum: ptrFloat(1),
				Maximum: ptrFloat(64),
			},
			"memory": {
				Type:    "string",
				Title:   plugin.LocalizedText{ZhCN: "内存大小", EnUS: "Memory"},
				Default: "4G",
				Description: plugin.LocalizedText{
					ZhCN: "例如 4G、6G、8G（至少 2G 推荐 4G）",
					EnUS: "e.g. 4G, 6G, 8G (4G recommended)",
				},
			},
			"disk_size": {
				Type:    "string",
				Title:   plugin.LocalizedText{ZhCN: "系统盘容量", EnUS: "Disk size"},
				Default: "32G",
				Description: plugin.LocalizedText{
					ZhCN: "精简配置 qcow2 磁盘，按实际写入占用宿主空间（默认 32G）",
					EnUS: "Thin-provisioned qcow2 disk; grows on demand (default 32G)",
				},
			},
			"disk_cache": {
				Type:    "string",
				Title:   plugin.LocalizedText{ZhCN: "磁盘缓存策略", EnUS: "Disk cache mode"},
				Default: "default",
				Enum:    []string{"default", "writeback", "none", "unsafe"},
				EnumLabels: []plugin.LocalizedText{
					{ZhCN: "默认（推荐）", EnUS: "Default (recommended)"},
					{ZhCN: "回写缓存（writeback）", EnUS: "Writeback"},
					{ZhCN: "直通 I/O（none + native AIO）", EnUS: "Direct I/O (none + native AIO)"},
					{ZhCN: "高性能非安全（unsafe，仅装机/临时）", EnUS: "Unsafe (fastest, scratch only)"},
				},
			},
			"firmware": {
				Type:    "string",
				Title:   plugin.LocalizedText{ZhCN: "固件模式", EnUS: "Firmware"},
				Default: "uefi",
				Enum:    []string{"uefi", "bios"},
				EnumLabels: []plugin.LocalizedText{
					{ZhCN: "UEFI (OVMF，推荐)", EnUS: "UEFI (OVMF, recommended)"},
					{ZhCN: "Legacy BIOS (SeaBIOS)", EnUS: "Legacy BIOS (SeaBIOS)"},
				},
			},
			"graphics": {
				Type:    "string",
				Title:   plugin.LocalizedText{ZhCN: "图形加速模式", EnUS: "Graphics acceleration"},
				Default: "virgl",
				Enum:    []string{"virgl", "venus", "safe2d"},
				EnumLabels: []plugin.LocalizedText{
					{ZhCN: "VirGL OpenGL ES 3.2（推荐，Bliss OS 已实测）", EnUS: "VirGL OpenGL ES 3.2 (recommended, verified on Bliss OS)"},
					{ZhCN: "Venus Vulkan + VirGL（实验性，需客体带 virtio Vulkan HAL）", EnUS: "Venus Vulkan + VirGL (experimental, requires guest virtio Vulkan HAL)"},
					{ZhCN: "安全 2D（无 3D 加速，排障兼容）", EnUS: "Safe 2D (no 3D, troubleshooting)"},
				},
			},
			"hostmem": {
				Type:    "string",
				Title:   plugin.LocalizedText{ZhCN: "Venus 显存映射窗口 (hostmem)", EnUS: "Venus host memory window (hostmem)"},
				Default: "4G",
				Enum:    []string{"2G", "4G", "8G"},
				EnumLabels: []plugin.LocalizedText{
					{ZhCN: "2G", EnUS: "2G"},
					{ZhCN: "4G（推荐）", EnUS: "4G (recommended)"},
					{ZhCN: "8G", EnUS: "8G"},
				},
			},
			"resolution": {
				Type:  "string",
				Title: plugin.LocalizedText{ZhCN: "初始分辨率（支持横屏/竖屏）", EnUS: "Initial resolution (landscape or portrait)"},
				Description: plugin.LocalizedText{
					ZhCN: "留空使用默认平板横屏，或填 1280x720 / 1920x1080 / 720x1280 / 1080x1920",
					EnUS: "Leave empty for default landscape, or specify e.g. 1280x720, 1920x1080, 720x1280, 1080x1920",
				},
			},
			"displays": {
				Type:    "integer",
				Title:   plugin.LocalizedText{ZhCN: "显示器数量", EnUS: "Display outputs"},
				Default: 1,
				Minimum: ptrFloat(1),
				Maximum: ptrFloat(4),
			},
			"borderless": {
				Type:    "boolean",
				Title:   plugin.LocalizedText{ZhCN: "全屏启动", EnUS: "Launch fullscreen"},
				Default: false,
			},
			"iso_path": {
				Type:  "string",
				Title: plugin.LocalizedText{ZhCN: "Android x86-64 安装镜像 ISO（可选）", EnUS: "Android x86-64 Installer ISO (optional)"},
				Description: plugin.LocalizedText{
					ZhCN: "本地 Bliss OS 16+ / Android-x86 / AOSP x86-64 ISO 路径",
					EnUS: "Path to a local Bliss OS 16+ / Android-x86 / AOSP x86-64 ISO",
				},
			},
			"adb_port": {
				Type:    "integer",
				Title:   plugin.LocalizedText{ZhCN: "ADB 端口转发（0 为关闭）", EnUS: "ADB port forward (0 = off)"},
				Default: 5555,
				Minimum: ptrFloat(0),
				Maximum: ptrFloat(65535),
				Description: plugin.LocalizedText{
					ZhCN: "映射到宿主 127.0.0.1:<端口> → 虚拟机 5555 (adbd)",
					EnUS: "Forwards host 127.0.0.1:<port> to guest port 5555 (adbd)",
				},
			},
			"extra_args": {
				Type:  "string",
				Title: plugin.LocalizedText{ZhCN: "自定义 QEMU 附加参数（高级）", EnUS: "Extra QEMU arguments (advanced)"},
			},
		},
	}
}

func androidSettingsSchema() *plugin.SettingsSchema {
	return &plugin.SettingsSchema{
		Title: plugin.LocalizedText{ZhCN: "Android 虚拟机配置", EnUS: "Android VM Settings"},
		Scope: "vm",
		Group: "hardware",
		Order: []string{
			"cpus", "memory", "disk_cache", "firmware", "graphics", "hostmem",
			"resolution", "displays", "borderless",
			"iso_path", "network", "adb_port", "audio", "clipboard", "extra_args",
		},
		Properties: map[string]plugin.SettingProperty{
			"cpus": {
				Type:    "integer",
				Title:   plugin.LocalizedText{ZhCN: "CPU 核心数", EnUS: "CPU cores"},
				Default: 4,
				Minimum: ptrFloat(1),
				Maximum: ptrFloat(64),
				Effect:  "next_start",
			},
			"memory": {
				Type:    "string",
				Title:   plugin.LocalizedText{ZhCN: "内存大小", EnUS: "Memory"},
				Default: "4G",
				Effect:  "next_start",
			},
			"firmware": {
				Type:    "string",
				Title:   plugin.LocalizedText{ZhCN: "固件模式", EnUS: "Firmware"},
				Default: "uefi",
				Enum:    []string{"uefi", "bios"},
				EnumLabels: []plugin.LocalizedText{
					{ZhCN: "UEFI (OVMF)", EnUS: "UEFI (OVMF)"},
					{ZhCN: "Legacy BIOS (SeaBIOS)", EnUS: "Legacy BIOS (SeaBIOS)"},
				},
				Effect: "next_start",
			},
			"graphics": {
				Type:    "string",
				Title:   plugin.LocalizedText{ZhCN: "图形加速模式", EnUS: "Graphics acceleration"},
				Default: "virgl",
				Enum:    []string{"virgl", "venus", "safe2d"},
				EnumLabels: []plugin.LocalizedText{
					{ZhCN: "VirGL OpenGL ES 3.2（推荐）", EnUS: "VirGL OpenGL ES 3.2 (recommended)"},
					{ZhCN: "Venus Vulkan + VirGL（实验性）", EnUS: "Venus Vulkan + VirGL (experimental)"},
					{ZhCN: "安全 2D", EnUS: "Safe 2D"},
				},
				Effect: "next_start",
			},
			"hostmem": {
				Type:    "string",
				Title:   plugin.LocalizedText{ZhCN: "Venus 显存映射窗口 (hostmem)", EnUS: "Venus host memory window (hostmem)"},
				Default: "4G",
				Enum:    []string{"2G", "4G", "8G"},
				EnumLabels: []plugin.LocalizedText{
					{ZhCN: "2G", EnUS: "2G"},
					{ZhCN: "4G", EnUS: "4G"},
					{ZhCN: "8G", EnUS: "8G"},
				},
				Effect: "next_start",
			},
			"disk_cache": {
				Type:    "string",
				Title:   plugin.LocalizedText{ZhCN: "磁盘缓存策略", EnUS: "Disk cache mode"},
				Default: "default",
				Enum:    []string{"default", "writeback", "none", "unsafe"},
				EnumLabels: []plugin.LocalizedText{
					{ZhCN: "默认", EnUS: "Default"},
					{ZhCN: "回写缓存（writeback）", EnUS: "Writeback"},
					{ZhCN: "直通 I/O（none + native AIO）", EnUS: "Direct I/O (none + native AIO)"},
					{ZhCN: "非安全缓存（unsafe）", EnUS: "Unsafe"},
				},
				Effect: "next_start",
			},
			"resolution": {
				Type:   "string",
				Title:  plugin.LocalizedText{ZhCN: "初始分辨率（支持横屏/竖屏）", EnUS: "Initial resolution (landscape or portrait)"},
				Effect: "next_start",
			},
			"displays": {
				Type:    "integer",
				Title:   plugin.LocalizedText{ZhCN: "显示器数量", EnUS: "Display outputs"},
				Default: 1,
				Minimum: ptrFloat(1),
				Maximum: ptrFloat(4),
				Effect:  "next_start",
			},
			"borderless": {
				Type:    "boolean",
				Title:   plugin.LocalizedText{ZhCN: "全屏启动", EnUS: "Launch fullscreen"},
				Default: false,
				Effect:  "next_start",
			},
			"iso_path": {
				Type:   "string",
				Title:  plugin.LocalizedText{ZhCN: "挂载安装 ISO（留空即弹出，运行中支持热换）", EnUS: "Attached ISO (empty to eject; live swap supported)"},
				Effect: "live",
			},
			"network": {
				Type:    "boolean",
				Title:   plugin.LocalizedText{ZhCN: "启用 VirtIO 网络", EnUS: "Enable VirtIO network"},
				Default: true,
				Effect:  "next_start",
			},
			"adb_port": {
				Type:    "integer",
				Title:   plugin.LocalizedText{ZhCN: "ADB 端口转发（0 为关闭）", EnUS: "ADB port forward (0 = off)"},
				Default: 5555,
				Minimum: ptrFloat(0),
				Maximum: ptrFloat(65535),
				Effect:  "next_start",
			},
			"audio": {
				Type:    "boolean",
				Title:   plugin.LocalizedText{ZhCN: "启用 VirtIO 音频", EnUS: "Enable VirtIO audio"},
				Default: true,
				Effect:  "next_start",
			},
			"clipboard": {
				Type:    "boolean",
				Title:   plugin.LocalizedText{ZhCN: "启用宿客剪贴板互通 (qemu-vdagent)", EnUS: "Enable clipboard sync (qemu-vdagent)"},
				Default: true,
				Effect:  "next_start",
			},
			"extra_args": {
				Type:   "string",
				Title:  plugin.LocalizedText{ZhCN: "自定义 QEMU 附加参数", EnUS: "Extra QEMU arguments"},
				Effect: "next_start",
			},
		},
	}
}
