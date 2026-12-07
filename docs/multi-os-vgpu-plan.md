# 多平台虚拟机与 vGPU 运行时演进方案（Multi-OS & vGPU Plan）

> 状态：**Phase 0 真机 PoC 与 Phase 1（`qemu-virtio` CI Alpha 发布、Linux VirtIO-GPU 3D 驱动、对齐 macOS 的向导/设置/分组运行时 UI、Linux `LEMONTOOLS` Guest Tools 与 GNOME Wayland 零弹窗剪贴板扩展、实时 3D 缩略图及每系统窗口图标）均已完成并经 Windows 11 WHPX 实机验证（`stable` 通道晋升待人工确认）**；下一阶段为 **Phase 2（Android x86-64）**。
> 关联文档：[`architecture.md`](architecture.md) · [`plugin-architecture.md`](plugin-architecture.md) · [`portable-runtime-spec.md`](portable-runtime-spec.md) · [`design-guidelines.md`](design-guidelines.md) · [`roadmap.md`](roadmap.md)

---

## 1. 背景、目标与核心架构决策

### 1.1 目标

在保持现有 macOS（`reims-vgpu`）稳定体验与免编译分发优势的前提下，将 Lemon-UNR 演进为面向 Windows x86-64 的统一桌面虚拟机工作台，支持四种客体系统：

- **macOS（x86-64）**：继续由 `reims-vgpu` 运行时提供 Metal → Vulkan 硬件加速。
- **Linux（x86-64）**：开箱即用的 VirtIO-GPU 3D 硬件加速桌面/开发环境。
- **Android（x86-64）**：复用同一条 VirtIO-GPU 3D 管线运行 Bliss OS / Android-x86 / AOSP，支持触控、ADB 与 CoW 秒级多开。
- **Windows（x86-64）**：先提供开箱稳定、带快照回滚与文件共享的开发/测试沙盒，并按需分层扩展 3D 能力。

### 1.2 核心架构决策（定型结论）

| 决策项 | 定型结论 | 核心依据与舍弃替代方案的原因 |
| :--- | :--- | :--- |
| **是否改造 `reims-vgpu` 协议** | **不改造** | 上游 `reims-graphics-pci`（PCI `1234:5247`）在协议切面（`docs/graphics-kext/design.md` Decided 2）、线协议（`reims_graphics_wire.h`）与平台层（`platform.rs`）均以 Apple Metal 对象与 AIR 着色器建模。让 Windows / Android 客体实现 Metal 驱动意味着双重翻译且零上游生态。 |
| **运行时是否合包** | **双轨隔离**（新增独立 `RuntimeKind`：`qemu-virtio`） | 保持 `reims-vgpu` 运行时纯净专注 macOS，避免拖慢上游同步、破坏 `vm-suspend` 兼容链或让仅用 macOS 的用户承担额外依赖体积与 GPL/LGPL 合规包成本。 |
| **非 macOS vGPU 路线** | **定型为「Venus（Vulkan）+ VirGL（OpenGL）」双支持**（均经 MSYS2 UCRT64 自包含构建 + SDL2 GL 呈现） | Phase 0 真机实测（Windows 11 WHPX + NVIDIA 独显）验证了 QEMU 11.1.90 + `winq-emu-virglrenderer`（含 NVIDIA `OPTIMAL` 互操作补丁）可同时跑通 Linux OpenGL 4.6、Linux Venus Vulkan 1.4 与 Android OpenGL ES 3.2。`virtio-gpu-rutabaga` + `gfxstream` 在 QEMU Windows 宿主下仅支持 `surfaceless` 经 pixman 回读且偏 MSVC 工具链，不作为主线。 |
| **非 macOS 驱动形态** | **内置统一 Go 引擎** `internal/driver/qemu` + 3 套 OS 档案（`linux` / `android` / `windows`） | 三大系统在 QEMU/WHPX 编排上复用率超过 85%，内置统一引擎避免维护三份重复外部 Sidecar 与跨进程同步负担；Go 层仅通过子进程调用外部运行时包，严格满足 Apache-2.0 / GPL 许可证防火墙；依然挂接在统一 `driver.Driver` 注册表下，不排斥第三方 L3 Sidecar 扩展。 |
| **Windows 客体 3D 策略** | **务实分层**：QEMU 默认官方签名 2D（`viogpudo`）+ 可选实验 3D（`viogpu3d`）；重度 DX12 远期留给独立 **Hyper-V GPU-P** 驱动 | `viogpu3d + neptune_umd` 目前无微软 WHQL 正式签名（需关闭 Secure Boot 并开启 `testsigning`），且在 Windows WHPX 宿主机下的稳定性待验证；同为 Windows 宿主机，Hyper-V 原生 GPU-P 才是重度 DX12/3D 的天花板，不应在 QEMU 里死磕未签名 WDDM 驱动。 |

---

## 2. 总体架构与目录边界

### 2.1 系统分层

```mermaid
flowchart TB
    subgraph UNR["Lemon-UNR 主程序 (Go + Wails, Apache-2.0)"]
        UI["GUI & CLI\n按 Capabilities 能力位驱动"]
        Router["driver.Router + runtime.KindRegistry"]
        Shared["宿主共享能力\nWHPX 体检 · 内存预检 · 大小核绑核 · Win10 冷重启 · QMP · 托盘 · WebDAV"]
        MacDrv["builtin.driver.reims-macos\n(macOS, 经 reims-ctl)"]
        subgraph QemuEngine["internal/driver/qemu (通用 WHPX/QEMU 引擎)"]
            LinDrv["builtin.driver.qemu-linux"]
            AndDrv["builtin.driver.qemu-android"]
            WinDrv["builtin.driver.qemu-windows"]
        end
        ExtDrv["外部 L3 Sidecar 驱动\n(含远期可选 Hyper-V GPU-P 驱动)"]
    end

    subgraph Runtimes["DataRoot/runtimes/ (独立压缩包 · 子进程调用 · 许可证隔离)"]
        RTMac["reims-vgpu 运行时\nreims-ctl + reims-util + QEMU (reims-graphics-pci)"]
        RTVirtio["qemu-virtio 运行时\nQEMU (WHPX + VirtIO-GPU Venus/VirGL) + OVMF + qemu-img"]
    end

    UI --> Router
    Router --> MacDrv & QemuEngine & ExtDrv
    MacDrv & QemuEngine --> Shared
    MacDrv -->|"子进程"| RTMac
    QemuEngine -->|"子进程"| RTVirtio
```

### 2.2 数据目录与隔离布局

严格遵循 [`portable-runtime-spec.md`](portable-runtime-spec.md) 与 [`plugin-architecture.md`](plugin-architecture.md) §5.2–5.3 的目录契约，存量 macOS 数据零迁移：

```text
<DataRoot>/
├── lemon-unr.json                  # 应用配置（含按 RuntimeKind 记录的激活运行时与通道偏好）
├── runtimes/
│   ├── <commit>/                   # 存量布局：默认归属 reims-vgpu 种类，保持不变
│   ├── current                     # 存量 reims-vgpu 当前激活链接，保持不变
│   └── qemu-virtio/                # 新增非 macOS 运行时种类目录
│       ├── <release-id>/           # 原子解压后的便携包（含 manifest.json / qemu/ / ovmf/）
│       └── current                 # qemu-virtio 当前激活版本
└── data/
    ├── reims-ctl/vms/<mac-vm>/     # macOS VM（含 .lemon-unr-driver = builtin.driver.reims-macos 与 vm.toml）
    └── qemu/vms/<guest-vm>/        # 非 macOS VM（含 .lemon-unr-driver + vm.json + disk.qcow2 + ovmf_vars.fd + qmp.sock）
```

### 2.3 宿主共享能力复用边界

| 宿主能力 | macOS | Linux | Android | Windows | 说明 |
| :--- | :---: | :---: | :---: | :---: | :--- |
| 免提权 WHPX 体检与 UAC 引导 | 复用 | 复用 | 复用 | 复用 | 统一在宿主机体检层执行 |
| 提交内存预检与安全档位推荐 | 复用 | 复用 | 复用 | 复用 | `qemu-system-x86_64.exe` 在 Windows 下同样一次性提交整块客体内存 |
| P / E / LP-E 大小核识别与实时绑核 | 复用 | 复用 | 复用 | 复用 | 统一按托管 VM PID 生效 |
| Win10 冷重启补偿（`-no-reboot` + 独立 QMP） | 复用 | 复用 | 复用 | 复用 | 均基于 WHPX，Win10 19045 缺少 `WHvResetPartition` 的约束相同 |
| QMP 截屏、缩略图、优雅关机与键入 | 复用 | 复用 | 复用 | 复用 | 统一走 `AF_UNIX` `qmp.sock`（非 TCP，避免客体经 SLIRP 访问） |
| 停机快照、CoW 秒级派生、扩容与空间回收 | 复用 | 复用 | 复用 | 复用 | 非 macOS 驱动直接调用 `qemu-img.exe` 管理 `qcow2` |
| 系统托盘独立子菜单与窗口置前 | 复用 | 复用 | 复用 | 复用 | 按托管 VM PID 识别窗口与状态 |
| 回环 WebDAV 共享目录 / 盘符只读共享 | 复用 | 复用 | 可选 | 复用 | Linux（`davfs2` / 文件管理器）、Windows（WebDAV 映射）均可原生挂载 |

---

## 3. `qemu-virtio` 便携运行时设计与发布体系

### 3.1 底层 QEMU 与 WHPX 底座

`qemu-virtio` 基于 `lemon-casino/vgpu` 内置的 QEMU 11.x（`vendor/qemu/`，当前版本 `11.1.90`）构建，直接继承本仓已经验证和沉淀的 Windows 关键修复：

- **WHPX 内存与 CPU 修复**：动态 `WHvMapGpaRange`（`accel/whpx/whpx-common.c`）、36/39-bit 宿主机 `phys-bits` 自动钳制（避免 OVMF 64-bit PCI 窗口越界崩溃）、Win10 SIPI 兼容修复；
- **存储与桌面增强**：`win32-native-aio`（原生 IOCP 异步 I/O）、`win32-clipboard`（`qemu-vdagent` 剪贴板通道）。

**源码级实现与 Phase 0 真机核实结论**：

- **WHPX + `blob=on,hostmem=4G` 动态映射已实机验证通过**：Windows 下 `vendor/qemu/hw/display/virtio-gpu-virgl.c` 走动态 subregion 路径（`memory_region_init_ram_ptr` + `memory_region_add_subregion_overlap`），配合 `hostmem=4G` 在 Windows 11 WHPX 上可被 Linux（Mesa 26.2 Venus）与 Android（Bliss OS 16.9）正常映射并工作，无 `WHvMapGpaRange` 报错。36/39-bit 物理地址宿主机上的边界仍标注**待验证**。
- **UEFI 固件加载约束**：QEMU 11.x 分发的 `edk2-x86_64-code.fd`（3.5 MiB）属于分片 pflash 镜像，不能使用 `-bios`，必须以 `-drive if=pflash,format=raw,readonly=on,file=...` 挂载（配合独立每机 NVRAM 变量盘或 OVMF 内置 `EmuVariableFvb` 回退）。
- **MSYS2 `sdl2-compat` 打包约束**：MSYS2 UCRT64 的 `SDL2.dll` 现由 `sdl2-compat` 提供，会在 `DllMain` 内通过 `LoadLibrary` 动态加载 `SDL3.dll`（静态 PE 导入表不可见），运行时打包脚本必须显式拷贝 `SDL3.dll` 并通过纯净 `PATH` 冒烟门禁。
- **NVIDIA Windows 宿主机 Venus/GL 互操作关键结论**：
  - 上游 `winq-emu-virglrenderer` 原版强行将外部交换链图像改写为 `VK_IMAGE_TILING_LINEAR`，并在 `vrend` 侧调用 `glTexParameteri(..., GL_TEXTURE_TILING_EXT, GL_LINEAR_TILING_EXT)` 与 `GL_DEDICATED_MEMORY_OBJECT_EXT = GL_TRUE`；在 NVIDIA Windows 驱动上，`GL_LINEAR_TILING_EXT` 返回 `GL_INVALID_VALUE (0x501)` 导致后续 `glTexStorageMem2DEXT` 失败并黑屏，且 `GL_DEDICATED_MEMORY_OBJECT_EXT = GL_TRUE` 在非 dedicated 分配下会破坏纹理。
  - 实机探针与客体实测确认的 NVIDIA 正确组合为：**Vulkan 侧保持 `VK_IMAGE_TILING_OPTIMAL` + GL 侧使用 `GL_OPTIMAL_TILING_EXT` 与 `GL_DEDICATED_MEMORY_OBJECT_EXT = GL_FALSE`（且保留上游跳过 `VREND_STORAGE_GL_MEMOBJ` 额外 R↔B 交换的逻辑）**；同时在 Linux GNOME Wayland 客体下需禁用上游合成 `dma-buf` 模拟层（`WINQ_DMABUF_SHIM_OFF=1`）以避免 Wayland 合成器显式同步阻塞。Intel / AMD Windows 宿主 GPU 的实机表现**待验证**。

### 3.2 图形后端主线与保底对照

| 维度 | 主线：Windows VirtIO-GPU **Venus（Vulkan）** | 稳态兜底：原生 **VirGL（OpenGL / GLES）** | 远期增强：原生 Vulkan 呈现窗口 |
| :--- | :--- | :--- | :--- |
| **核心组件** | `winq-emu-virglrenderer`（Win32 外部内存/fence shim + 进程内线程 + DXVA 视频硬解 + NVIDIA `OPTIMAL` 互操作补丁）+ Vulkan Loader + SDL2 (`sdl2-compat`) GL | 同一运行时包内直接以 `-device virtio-vga-gl`（不启 `venus=on,blob=on`）运行原生宿主机 OpenGL 4.6 + SDL2 GL | 复用 `reims-vgpu` 内与 Metal 解耦的 `reims-vgpu-window`（SDL3 + 原生 Vulkan Swapchain）承接 VirtIO-GPU 呈现 |
| **QEMU 参数形态** | `-device virtio-vga-gl,blob=on,hostmem=4G,venus=on` + `-display sdl,gl=on` | `-device virtio-vga-gl` + `-display sdl,gl=on` | 替代 QEMU SDL2 GL 窗口，统一热切全屏、无黑边缩放与低延迟体验 |
| **支持范围** | Linux（OpenGL 4.6 + Vulkan 1.4）、Android（GLES 3.2；Vulkan HAL 兼容待 Phase 2 深入）、Windows 实验 3D（`viogpu3d + neptune_umd`） | Linux（OpenGL 4.6）、Android（OpenGL ES 3.2，开箱稳态） | 在主线稳定后再立项评估 |
| **当前状态** | NVIDIA 宿主机 + Linux Fedora 45（`vkcube`）已实机验证通过；Intel / AMD 宿主机与 Android Vulkan **待验证** | NVIDIA 宿主机 + Linux / Android 均已实机验证流畅通过 | 中长期探索项，不在首期范围 |

### 3.3 运行时包格式与 `manifest.json` 契约

沿用 [`portable-runtime-spec.md`](portable-runtime-spec.md) 的原子安装、`SHA256SUMS.txt` 强校验、符号分离与源码归档规范：

```text
qemu-virtio-win-x64-<release-id>/
├── manifest.json       # kind="qemu-virtio", runtime_api="1.0.0", capabilities=[...], 上游 commit / 补丁清单 / SHA-256
├── NOTICE.md           # 上游与第三方许可声明
├── licenses/           # GPL-2.0、LGPL-3.0、MIT、Apache-2.0 等许可证全文
├── patches/            # 实际应用的全部补丁原文
├── qemu/
│   ├── bin/
│   │   ├── qemu-system-x86_64.exe
│   │   ├── qemu-img.exe
│   │   └── *.dll       # 自包含运行时库（virglrenderer / libepoxy / ANGLE / GTK 或 SDL2 等）
│   └── share/
│       ├── edk2-x86_64-code.fd
│       ├── edk2-i386-vars.fd
│       └── ...         # x64 BIOS / keymaps / 固件
└── tools/              # [可选，按需] swtpm 等辅助工具
```

`manifest.json` 能力位（`capabilities`）采用显式声明，驱动与前端不得通过文件名猜测能力：

- `virtio-gpu-virgl`：支持 VirGL OpenGL 3D 加速；
- `virtio-gpu-venus`：支持 Venus Vulkan 3D 加速；
- `virtio-gpu-blob-hostmem`：经真机验证支持 WHPX 下 `blob=on` + `hostmem` 动态映射；
- `ovmf-x64`：内置 x64 UEFI 固件；
- `win32-native-aio` / `win32-clipboard` / `win32-vm-icon` / `win10-startup-ipis`：复用现有能力标识，并支持经 `LEMON_VM_ICON` 在 SDL2 窗口首帧显示前设置每系统独立窗口/任务栏图标；
- `swtpm`（可选）：内置模拟 TPM 2.0 支持。

### 3.4 本地与 CI 分工、构建归属及开源合规

最终用户**全程免编译、应用内一键下载安装**，构建与验证严格分工如下：

| 阶段 / 产物 | 构建方式 | 验证方式 |
| :--- | :--- | :--- |
| **Phase 0（PoC 探路）** | 本地 MSYS2 编译，**或**通过 GitHub Actions 手动 `workflow_dispatch`（`publish=false`，仅输出 Artifact）云端编译 | **必须本地真实 Windows 宿主（WHPX + 物理 GPU）验证** |
| **`qemu-virtio` 正式运行时** | **GitHub Actions CI（`windows-latest`）自动构建与打包**，同步产出：`win-x64` 主包、`symbols` 符号包、`src` 源码与补丁包、`msys2-src` copyleft 源码包、`SHA256SUMS.txt` | ① CI 执行纯净 `PATH` 准入检查（哈希、许可证、设备枚举、`qemu-img` 读写）；<br>② 发布为 GitHub Pre-release（**`alpha`**）；<br>③ 本地真机完成 Linux / Android / Windows 启动与 3D 冒烟后，**人工确认晋升为 `stable`** |
| **Lemon-UNR 客户端** | 本地调试 + `lemon-casino/UNR` 现有 `ci.yml` / `release.yml` 自动出包 | 本地 `go test` + 双平台 CI 校验 + 真机端到端验收 |

**CI 仓库归属分界**：
- **初期推荐**：在 `lemon-casino/vgpu` 中新增独立工作流（例如 `runtime-virtio-preview.yml`，使用独立 tag 前缀 `virtio-<id>`），不与 macOS `runtime-preview.yml` 互相触发，直接共享同一份 `vendor/qemu/` 与 `packaging/windows-runtime/scripts/` 打包合规脚本。
- **长期分仓条件**：若 Phase 0 验证后需长期独立维护 `virglrenderer` Windows Venus 补丁队列或大量非 macOS 专属组件，则迁出至独立运行时仓库（如 `lemon-casino/qemu-virtio`），让 Release 列表与客户端下载源彻底隔离。

---

## 4. 四大客体系统设计规格矩阵

### 4.1 统一对比矩阵

| 维度 | macOS（已有） | Linux（x86-64） | Android（x86-64） | Windows（x86-64） |
| :--- | :--- | :--- | :--- | :--- |
| **驱动 ID** | `builtin.driver.reims-macos` | `builtin.driver.qemu-linux` | `builtin.driver.qemu-android` | `builtin.driver.qemu-windows` |
| **依赖运行时** | `reims-vgpu` | `qemu-virtio` | `qemu-virtio` | `qemu-virtio`（远期可选 `hyperv-gpup`） |
| **系统来源** | Apple 离线包 / 本地安装器 / 导入磁盘 | 发行版 ISO / Cloud Image（`qcow2`） | Bliss OS / Android-x86 / AOSP x86-64 ISO 或镜像 | Windows 10/11 官方 ISO（用户自备） |
| **固件引导** | OpenCore | OVMF UEFI | OVMF UEFI（兼容传统引导回退） | OVMF UEFI（含独立 `ovmf_vars.fd`） |
| **默认显卡** | `reims-graphics-pci` | `virtio-gpu`（优先 Venus，回退 VirGL，支持纯 2D 安全模式） | `virtio-gpu`（默认 VirGL GLES 3.2，可选实验性 Venus 与安全 2D） | V1：`virtio-gpu` + 官方签名 `viogpudo`（稳态 2D）<br>V2 实验项：Venus + `viogpu3d/neptune_umd` |
| **输入设备** | `reims-vgpu-window` 键鼠 | `usb-tablet` / `virtio-tablet` + 键盘 | `virtio-tablet`（触控）+ 横竖屏分辨率档位 | `usb-tablet` / `virtio-tablet` + 键盘 |
| **音频设备** | `intel-hda` | `virtio-snd` 或 `intel-hda` | `virtio-snd` 或 `intel-hda` | `intel-hda` |
| **网络与连接** | SLIRP / Npcap 物理桥接 + SSH / 自定义端口转发 + 宿主代理中继 | SLIRP / Npcap 物理桥接 + SSH / 自定义端口转发 + 宿主代理中继（支持 Cloud-Init 注入公钥） | SLIRP / Npcap 桥接 + **默认 ADB `5555` 端口转发与探测** + 自定义端口转发/代理中继 | SLIRP（`virtio-net`）+ 可选 RDP `3389` / SSH 转发 |
| **宿客互通** | Guest Tools（`REIMSTOOLS`：剪贴板 + WebDAV） | Linux Guest Tools（`LEMONTOOLS`：GNOME / KDE / wlroots / X11 双向剪贴板与拖放 + `~/Lemon-Shared` & 自定义共享/盘符书签 + 防休眠 + 宿主代理/DNS 转发） | `qemu-vdagent` 剪贴板 + ADB 文件推送/终端直连 | 自动挂载 `virtio-win` ISO + `qemu-vdagent` 剪贴板 + WebDAV 盘符共享 |
| **能力位（`Capabilities`）** | 保留现有全部能力位 | `snapshot` `cow_clone` `resize` `qmp` `ssh` `affinity` `uefi_iso` `cloud_init` `virtio_gpu` `guest_tools`（Safe 2D 下额外启用 `suspend`） | `snapshot` `cow_clone` `resize` `qmp` `affinity` `uefi_iso` `adb` `virtio_gpu` `clipboard`（Safe 2D 下额外启用 `suspend`） | `snapshot` `cow_clone` `resize` `qmp` `affinity` `uefi_iso` `rdp` `virtio_win` |

### 4.2 非 macOS 客体专属工程要点与「待验证」清单

1. **Linux 客体（Phase 1 与 macOS 能力对齐已全部落地）**
   - 支持 4 种创机来源 + 既有 Linux 目录就地导入（`vms-registry.json`），对齐 macOS 5 步向导与 6 分类设置弹窗；支持磁盘 I/O 缓存策略（`default` / `writeback` / `none`+`aio=native` / `unsafe`）、初始分辨率（`xres`/`yres`）、1–4 路多显示器（`max_outputs`）、全屏启动（`-full-screen`）、运行中 QMP 光驱热插拔/弹出与 Safe 2D 模式下的实时挂起/恢复（QEMU `virtio-gpu-base.c` 对 3D VirGL/Venus 设有 `migration_blocker`，仅 Safe 2D 开放 `suspend` 能力位）。
   - 宿主共享能力已全量接通：P/E 核 CPU 亲和与 EcoQoS、排障包自动采集 `qemu.log` 与 `qemu-virtio` 运行时诊断、Win10 `-no-reboot` 冷重启补偿、Npcap 物理网卡桥接与运行中热切出口（附独立 `reimstools-net` 管理网卡）、自定义 SLIRP 端口转发（QMP 热生效 + 持久化）、宿主代理中继以及全套 CLI 子命令（`create`/`set`/`snapshot`/`clone`/`logs`/`import`/`suspend`/`resume`/`discard-suspend`）。
   - 宿客互通通过热插拔 `LEMONTOOLS.iso` 安装 Python 3 Linux Guest Agent，提供双向图文/文件剪贴板（含无窗口 Wayland 探针与原生 GNOME Shell 45–50 D-Bus 扩展）、跨桌面环境双向拖放（GNOME Shell + KDE Plasma Dolphin + wlroots Hyprland/Sway + X11 `xdotool`/`xprop`/`XdndSelection`）、`systemd-inhibit` 防休眠、宿主代理自动同步（`proxy.env` + Shell RC 托管块 + GNOME/KDE 代理设置）、回环 UDP `127.0.0.1:15353` 宿主机 DNS 转发器及启停脚本、以及 `~/Lemon-Shared` 与自定义共享目录/Windows 盘符 GTK 文件管理器书签。
   - 预览缩略图在 Windows 下优先经 DWM `PrintWindow` 捕获 VirtIO-GPU 3D 实时桌面，并通过 `internal/osicons`（`WM_SETICON` + `LEMON_VM_ICON`）独立呈现 Linux 窗口与任务栏图标。
   - **真机待验证项**：Intel / AMD Windows 宿主 GPU、36/39-bit 物理地址宿主 `phys-bits` 边界、KDE Plasma / Hyprland / X11 客体真机双向拖拽实测，以及人工确认后将 `qemu-virtio` 从 `alpha` 晋升至 `stable`。

2. **Android 客体（仅 x86-64，Phase 2 客户端能力已落地）**
   - 明确**不做 ARM64 Android**（x86-64 Windows 宿主机运行 `qemu-system-aarch64` 只能走 TCG 软件模拟，不具备实用性能）。
   - 面向 Bliss OS / Android-x86 / AOSP + Mesa x86-64 发行版，新增 `builtin.driver.qemu-android` 档案（默认 VirGL OpenGL ES 3.2 稳态档位，可选实验性 Venus 与安全 2D），自动启用 `virtio-tablet-pci` 绝对指针触控与独立多分辨率 Android 窗口/任务栏图标（`internal/osicons/icons/android.ico`）。
   - 放宽分辨率校验范围至 `360–5120 × 360–4320`，创建向导与设置弹窗内置横屏平板（`1280×720` / `1920×1080`）与竖屏手机（`720×1280` / `1080×1920` / `540×960`）预设。
   - 默认按 Android 奇数端口惯例（`5555, 5557, 5559, ...`）为每台实例分配隔离的宿主机回环 ADB 端口（`127.0.0.1:<port> → 5555`）并纳入全应用端口冲突检测；详情页与设置弹窗内置原生 24 字节 ADB `CNXN`/`AUTH` 协议探测（不依赖本机 `adb.exe`）、一键复制 `adb connect` 与一键打开 ADB 终端；CoW 派生自动分配新 MAC 与不冲突 ADB 端口支持秒级克隆多开；CLI 支持 `--driver android` 与 `--adb-port`。
   - **已验证（Phase 0，Bliss OS 16.9.7 / Android 13 x86-64）**：VirGL OpenGL ES 3.2（`Mesa 24.0.8` + `minigbm_arcvm` + `drm_minigbm_celadon`）硬件加速、`virtio-tablet-pci` 触控、SLIRP 网络与 `127.0.0.1:5555` 免配置 ADB 直连均在 WHPX 实机一次通过；客体内核同时识别到 `blob resources`、`host visible region (4 GiB)` 与 `VENUS` capset。
   - **真机待验证项（Phase 2 端到端验收）**：从 Lemon-UNR 客户端端到端完成 Bliss OS x86-64 持久磁盘安装并重启进桌面、音频稳定性、CoW 克隆第二台独立实例并发启动与双 ADB 端口直连、Android `vulkan.virtio.so`（Mesa 24.0.8）在 `gpuservice` 中未枚举出物理设备（`cmd gpu vkjson` 返回 `{}`）的根因定位，以及 `libhoudini` / `libndk_translation` ARM 转译层在 WHPX CPUID 下的兼容性。

3. **Windows 客体（分层务实）**
   - **驱动安装体验**：支持一键下载或本地指定官方签名 `virtio-win` ISO，创建 Windows VM 时作为第二只读光驱自动挂载，解决装机阶段识别 VirtIO 磁盘/网卡与安装 `viogpudo` 驱动的痛点。
   - **Win11 装机门槛（TPM 2.0 / Secure Boot）**：需在 Phase 3 明确二选一或双支持：① 评估在运行时附带 Windows 可用 `swtpm` 模拟 TPM 2.0（**待验证**）；② 或在创建向导提供官方标准的无人值守应答盘 / 安装引导提示（不修改用户 ISO 原文件）。
   - **3D 加速边界**：
     - QEMU 路线：`viogpu3d.sys + neptune_umd.dll + vulkan_virtio.dll` 仅作为高级实验选项开放，开启前需在界面明确告知「须关闭 Secure Boot 并启用 `testsigning`，部分商业/反作弊软件不可用」，其与 Windows WHPX + Venus + `hostmem` 的真实兼容性**待验证**。
     - 高性能 3D 预留路线：若后续出现强 DX12 / 重度 3D 需求，通过新增独立 `hyperv-gpup` 驱动插件（同样实现 `driver.Driver`）调用宿主机原生 Hyper-V GPU-P，而非在 QEMU 内长期维护自定义 WDDM 驱动。

---

## 5. Lemon-UNR 客户端改造契约

### 5.1 后端生命周期全链路收口到 `driverRouter`

当前 `internal/driver`（[`driver.go`](../internal/driver/driver.go)）与 `internal/runtime/kinds.go`（[`kinds.go`](../internal/runtime/kinds.go)）的底层抽象已经就绪，但 `internal/app` 中仅有 `ListDrivers` 和 `CreateVMWithDriver` 接入了 `a.driverRouter`（[`plugins_flow.go`](../internal/app/plugins_flow.go)）。Phase 1 需按以下清单完成全链路收口，且对 `builtin.driver.reims-macos` 保持 **100% 行为兼容**：

| 流程域 | 现有实现现状 | 改造目标 |
| :--- | :--- | :--- |
| **VM 列表与状态轮询** | `listVMsInternal` / `GetState` 直接调 `reims.Client.List` | 改为经 `driverRouter.ListAllVMs` 聚合全部已启用驱动与「驱动不可用」VM；`AppState` 输出包含 `driver_id`、`capabilities` 与驱动摘要 |
| **VM 详情与设置** | `GetVMDetail` / `SetVM` 绑定 `reims.VMDetail` | 扩展统一详情模型（兼容保留 macOS 专属结构，非 macOS 走 `DriverData` + `SettingsSchema`），写入按 `driverRouter.ResolveVM` 分派 |
| **启停与删除** | `StartVM` / `StopVM` / `DeleteVM` 直接组装 `reims.Client` | 按归属驱动分派；通用前置动作（提交内存预检、大小核绑核、Win10 冷重启 QMP 监视、运行态轮询、托盘同步）抽到宿主公共层，由 macOS 与 QEMU 驱动共同复用 |
| **快照 / CoW / 扩容** | `clone_flow.go` / `disk_flow.go` / `snapshot` 直接调 `reims.Client` | 按 `ActionDriver`（`InvokeAction`）或扩展可选接口分派；`reims-macos` 走原实现，`qemu` 驱动走 `qemu-img` 实现 |
| **QMP 截屏、键入与窗口置前** | 通过 `reims.VMDetail` 读取 `qmp.sock` 与 PID | 统一由驱动返回 `QMPSocketPath` 与托管 `PID`，截屏、缩略图、发送文本、窗口置前自动覆盖四平台 |
| **CLI 对齐** | `vm create --driver` 仅覆盖部分子命令 | 保证 `lemon-unr vm list/show/start/stop/set/delete/snapshot/clone` 全部按 `.lemon-unr-driver` 自动路由 |

### 5.2 通用驱动引擎 `internal/driver/qemu` 设计

新建 `internal/driver/qemu` 包，承接 Linux / Android / Windows 三套内置驱动：

- **声明式配置（`vm.json`）**：每台非 macOS VM 在 `<DataRoot>/data/qemu/vms/<name>/` 下保存独立 `vm.json`（版本号、OS 档案类型、CPU、内存、磁盘列表、ISO 挂载、显卡模式、显存 `hostmem`、分辨率、端口转发、固件路径、用户额外参数）与 `.lemon-unr-driver`。界面永不直接拼接原始命令行，且绝不触碰 macOS `reims-ctl set` 写入铁律。
- **OS Profile 抽象**：通过轻量 Profile 定义各系统默认参数（默认显卡、默认磁盘/网卡/音频/输入控制器、是否自动挂 `virtio-win` / 启用 ADB 转发 / 生成 `cloud-init` seed），共用同一套启停、校验、磁盘与 QMP 代码。
- **参数白名单与校验**：启动前统一校验 CPU 核数、宿主机可用提交内存、运行时 `manifest.json` 能力位（例如选中 Venus 3D 时校验运行时是否具备 `virtio-gpu-venus` 与 `virtio-gpu-blob-hostmem`）、ISO 路径存在性及端口冲突；非法配置在启动前拦截并给出稳定错误码（`CodedError`）。
- **进程生命周期**：统一经宿主托管启动 QEMU 进程并记录 PID，支持优雅关机（QMP `system_powerdown` 超时后允许用户强制关机）、`Win10` `-no-reboot` 冷重启拉起与异常退出日志采集。

### 5.3 多 `RuntimeKind` 管理

扩展 `internal/runtime` 与 `internal/config`：

- `config.Config` 支持按 `RuntimeKind` 存储各自的激活版本与通道设置（保留旧字段平滑兼容存量 `reims-vgpu` 配置）。
- `internal/runtime/kinds.go` 注册 `qemu-virtio` 为内置运行时种类（声明 `RequiredFiles`、`DefaultAPIVersion` 与独立 Release 源）。
- 内核管理页按运行时种类分组展示：已安装版本、可用 `stable`/`alpha` 发布、来源与补丁声明、一键下载/校验/切换与按「使用中不可移除」规则清理。

### 5.4 前端能力位驱动界面

严格遵循 [`design-guidelines.md`](design-guidelines.md) 的视觉、文案与防堆叠规范：

- **侧栏**：每个 VM 条目按系统类型展示清晰的系统图标（macOS / Linux / Android / Windows），状态模型与右键菜单保持一致。
- **创建向导**：保留现有 `CreateWizard.tsx` 顶部系统/驱动选择入口，选中 macOS 走原生分步向导，选中 Linux / Android / Windows 渲染对应预设向导或 `CreateSchema` 表单；未安装对应运行时时，在向导内提供直接跳转或一键下载引导。
- **详情页与设置页**：严格依据 `VMInfo.Capabilities` 控制区块显隐（例如无 `opencore`/`recovery` 能力位时不显示恢复模式和重建 OpenCore；具备 `adb` 能力位时在连接区展示 ADB 地址与一键复制；具备 `uefi_iso` 能力位时支持热插拔/弹出安装 ISO）。

---

## 6. 分阶段开发路线与验收标准

开发严格按 **Phase 0 → Phase 1 → Phase 2 → Phase 3** 推进，上一阶段未通过硬性验收前不进入下一阶段大规模编码。

### Phase 0：`qemu-virtio` 3D 运行时 PoC（技术定型 — 已完成）

- **目标**：以最小成本验证 Windows 宿主机 + WHPX 下 VirtIO-GPU 3D 的真实可用性与上限，拍板最终图形方案。
- **已完成成果与真机验收结论**：
  1. 在隔离实验分支验证了 `lemon-casino/vgpu` 内置 `vendor/qemu`（11.1.90）与 `cmspam/winq-emu-virglrenderer`（MSYS2 UCRT64 + SDL2 GL）的自包含构建、DLL 收集（含 `SDL3.dll`）与纯净 `PATH` 冒烟门禁，对现有 macOS `reims-vgpu` 运行时零影响。
  2. 在真实 Windows 11 WHPX + NVIDIA 独显宿主机完成全部验证矩阵：
     - **A 项（Linux + Venus 主线）**：通过。Fedora 45（Linux 7.2 / GNOME 51 Wayland / Mesa 26.2）识别到 `Virtio-GPU Venus`（Vulkan 1.4），应用 NVIDIA `OPTIMAL` 互操作补丁并配合 `WINQ_DMABUF_SHIM_OFF=1` 后，`vkcube` 与桌面均流畅运行、无黑屏/卡死与 `WHvMapGpaRange` 报错；同时确认正式补丁须保留上游对 `VREND_STORAGE_GL_MEMOBJ` 跳过额外 R↔B 交换的逻辑以保证色彩准确。
     - **B 项（Linux + VirGL 保底 & UEFI 对比）**：通过。纯 VirGL OpenGL 4.6 桌面流畅稳固；UEFI 通过 `if=pflash,readonly=on` 加载 `edk2-x86_64-code.fd` 与 BIOS 同样流畅启动。
     - **C 项（Android 探路）**：通过。Bliss OS 16.9.7（Android 13 x86-64）在 VirGL 与 Venus 模式下均顺利进桌面，`SurfaceFlinger` 运行在宿主机 GPU 加速的 OpenGL ES 3.2，`virtio-tablet-pci` 与 ADB `127.0.0.1:5555` 直连一次通过；Android Vulkan HAL（`vulkan.virtio.so`）物理设备枚举留作 Phase 2 增强项。
- **定型决策**：采用 **「Venus（Vulkan）+ VirGL（OpenGL/GLES）」双支持单包方案**进入 Phase 1（Linux 默认支持 VirGL/Venus 切换，Android 默认 VirGL GLES 3.2 稳态档位，Intel/AMD 宿主与 Windows 客体 `viogpu3d` 在后续真机继续补齐验证）。

### Phase 1：多驱动主链路打通 + `qemu-virtio` CI + 首发 **Linux**（已完成开发与 Windows 11 实机验证）

- **前置条件**：Phase 0 图形方案定型且构建配方可复现。
- **已完成成果**：
  1. **运行时 CI 上线**：`lemon-casino/vgpu` 已上线 `runtime-virtio-preview.yml`，产出主包、符号包、源码包、MSYS2 copyleft 源码包与 `SHA256SUMS.txt` 并通过 `alpha` 准入检查；同时支持 `LEMON_VM_ICON` 首帧窗口图标与中性默认 PE 图标。
  2. **客户端多驱动收口与分类管理**：完成 `driverRouter` 全链路路由、多 `RuntimeKind` 管理与本机页按 `macOS · Lemon vGPU` / `Linux / 通用 · VirtIO-GPU` / `更新通道` 分类展示。
  3. **完整 Linux 桌面与宿主能力对齐**：落地 `internal/driver/qemu` + `builtin.driver.qemu-linux`、5 步向导（含磁盘缓存/分辨率/多屏/全屏与目录就地导入）、6 分类设置弹窗（含 CPU 亲和、Npcap 物理桥接、自定义端口转发、宿主代理中继、自定义共享目录与 Windows 盘符共享）、运行中 QMP 光驱热换盘与 Safe 2D 挂起/恢复、全套 CLI 路由、`LEMONTOOLS.iso`（防休眠、宿主机 DNS、宿主代理、共享书签与 GNOME/KDE/wlroots/X11 双向拖拽）、DWM 实时 3D 缩略图及多分辨率 Linux 窗口/任务栏图标。
  4. **回归守护**：`go vet`（双平台）、Go/前端单测与真机 Fedora Workstation 3D 桌面端到端验收均已通过，macOS 现有链路零回归；`qemu-virtio` 晋升 `stable` 仍遵循人工确认红线。

### Phase 2：上线 **Android（x86-64）**（客户端能力已实现，端到端真机安装/多开待验证）

- **前置条件**：Phase 1 `qemu-virtio` 与 `internal/driver/qemu` 通过真机验收。
- **已完成开发**：
  1. 新增 `builtin.driver.qemu-android` 档案（复用 `internal/driver/qemu` 与 `qemu-virtio`），注册于 `builtin.core`，支持独立多分辨率 Android 窗口/任务栏图标（`android.ico`）、默认 VirGL OpenGL ES 3.2（可选实验性 Venus / Safe 2D）与 `virtio-tablet-pci`。
  2. 实现 Android 专属能力：横屏平板与竖屏手机分辨率预设（`360–5120 × 360–4320`）、自动分配并转发宿主机回环 ADB 端口（`5555/5557/5559...` + 跨 VM 端口冲突检测）、原生 ADB `CNXN`/`AUTH` 实时连通探测、一键复制 `adb connect` 与一键打开 ADB 终端、CoW 派生自动隔离 MAC 与 ADB 端口、5 步创建向导、按能力位门控的 6 分类设置弹窗以及 CLI（`--driver android` / `--adb-port`）。
- **真机验收门槛（待验证）**：
  - 真实宿主完成 Bliss OS x86-64 从 ISO 安装到持久磁盘重启进桌面、3D 加速生效、`adb connect` 成功连接、音频可用，以及 CoW 克隆出第二台独立实例并并发启动；另继续排查 Android `vulkan.virtio.so` 与 `libhoudini`/`libndk_translation` 兼容性。

### Phase 3：上线 **Windows（x86-64）**（先稳后强）

- **前置条件**：Phase 1 底座稳定；V2 3D 路径依赖 Phase 0/1 确认 Venus + `hostmem` 稳定。
- **任务清单**：
  1. **V1（稳态版）**：新增 `builtin.driver.qemu-windows` 档案；实现 OVMF 独立变量盘、Win11 装机门槛处理（按实测结论确定 `swtpm` 或引导方案）、自动挂载 `virtio-win` 驱动 ISO（磁盘/网卡/`viogpudo` 2D）、剪贴板与 WebDAV 盘符共享、快照/CoW 沙盒回滚。
  2. **V2（按需 3D 增强，可分期）**：
     - 若 Venus + `hostmem` 在 WHPX 稳定，在高级设置增加「实验性 3D（`viogpu3d + neptune_umd`）」开关并附明确签名/安全启动提示，实机验证 Windows 11 DWM 与基础 3D 负载；
     - 若需重度 DX12/游戏/专业图形场景，单独立项开发独立 `hyperv-gpup` 驱动插件接入 `driverRouter`。
- **硬性验收门槛**：
  - V1：真实宿主完成 Windows 10/11 从官方 ISO 安装到桌面、识别 VirtIO 磁盘与网络、窗口分辨率适配、剪贴板/共享文件可用、停机快照回滚与正常关机无异常。

---

## 7. 明确的非目标与红线

- **绝不破坏 macOS 稳定通道**：任何非 macOS 改动不得引入 macOS VM 回归、不得强制 macOS 用户下载额外运行时、不得绕过 `reims-ctl set` 直改 `vm.toml`。
- **绝不打包分发专有系统镜像或闭源驱动**：不托管任何 Apple 系统文件、Windows ISO、闭源 ARM 转译二进制或未授权 ROM；所有客体系统镜像与安装介质均由用户从官方来源获取或本地导入。
- **绝不放松开源合规底线**：`qemu-virtio` 运行时作为公开 GitHub Release 分发时，必须同处附带完整对应源码包、补丁原文、MSYS2 copyleft 源码包、许可证文本与 `SHA256SUMS.txt`。
- **绝不用 CI 绿灯替代真机冒烟**：CI 仅产出 `alpha` 预发布；凡未经过真实 Windows 宿主 WHPX + 物理 GPU 端到端冒烟验证并人工确认的运行时，禁止晋升为 `stable`。
- **暂不做 ARM64 跨架构慢速模拟**：在 x86-64 Windows 宿主机上不以 TCG 模拟 ARM64 Android / Linux / Windows 作为正式产品能力。
