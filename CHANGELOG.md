# 更新日志

本文件只记录 Lemon-UNR 桌面应用的变化。便携运行时（Windows `runtime-*` / `virtio-*` 与 Linux `linux-runtime-*` / `linux-virtio-*`）的版本另见 [lemon-casino/vgpu Releases](https://github.com/lemon-casino/vgpu/releases)。

## v0.5.0 — 2026-12-13

### 新功能

- **正式推出 Linux x86-64 桌面与命令行版本（Windows + Linux 双宿主机全覆盖）**：完整支持在 Ubuntu 22.04+、Debian 12+、Fedora 39+、Arch Linux 等现代 x86-64 Linux 发行版上免编译运行具备 **Lemon vGPU（Vulkan + KVM）** 硬件加速的 macOS 虚拟机，以及具备 **VirtIO-GPU（Venus / VirGL + KVM）** 3D 加速的 Linux 与 Android 虚拟机；每次发布同步提供便携单文件 `.AppImage`（支持应用内一键自更新）、Debian / Ubuntu `.deb` 安装包与通用 `.tar.gz` 压缩包，并基于 WebKit2GTK 4.1 与软件合成策略消除 NVIDIA Wayland DMA-BUF 白屏与显存争用。
- **Linux 双轨便携运行时在线拉取与隔离校验**：客户端在 Linux 宿主机自动对接 `lemon-casino/vgpu` 的 `linux-runtime-*`（macOS `Lemon vGPU` + VA-API / NVDEC 硬解）与 `linux-virtio-*`（QEMU VirtIO-GPU Venus / VirGL + OVMF）独立发布通道，与 Windows 客户端完全隔离互不干扰；启动子进程自动注入 `qemu/lib` `LD_LIBRARY_PATH`，并在离线导入压缩包时自动校验 `manifest.json` 平台兼容性。
- **Linux KVM / Vulkan / 混合架构 CPU 体检与 `sched_setaffinity` 1:1 线程绑核**：原生探测 `/dev/kvm` 读写权限与内核模块状态、`/sys/module/kvm_*/parameters/nested` 嵌套虚拟化、`/sys/class/drm` 与 Vulkan ICD 清单显卡兼容性、`xrandr` / DRM 多显示器分辨率与缩放、PipeWire / PulseAudio / ALSA 音频后端及 `/proc/mounts` 挂载磁盘；通过 `/sys/devices/cpu_core` 与 `cpu_atom` 识别 Intel P-Core / E-Core / LP-E 混合拓扑，并通过 `sched_setaffinity` 对 `/proc/<pid>/task/*` 实现进程级亲和与 QMP 1:1 物理核 vCPU 线程级绑定及 I/O 辅助线程隔离。
- **纯 Go D-Bus `StatusNotifierItem` 系统托盘与 `AF_PACKET` 物理网卡二层桥接**：零外部 C 依赖实现 Freedesktop `org.kde.StatusNotifierItem` + `com.canonical.dbusmenu` + `org.freedesktop.Notifications` 动态托盘菜单与桌面通知（在无托盘宿主的纯净 GNOME 会话自动优雅降级为关闭窗口直接退出，杜绝隐藏无入口）；并基于 Linux `AF_PACKET` 原始套接字、`PACKET_MR_PROMISC` 混杂模式与 `AF_UNIX` `SO_PEERCRED` QEMU 进程鉴权实现免 Npcap 的每虚拟机独立物理有线/无线网卡二层桥接。
- **Linux Wayland / X11 双向剪贴板、桌面集成与密钥保护**：支持 Wayland（`wl-clipboard`）与 X11（`xclip` / `xsel`）下的文本、PNG 图片及 `text/uri-list` 文件复制粘贴（规避后台选区守护进程标准输出管道挂起），支持 `org.freedesktop.FileManager1` 文件高亮定位、14 种主流 Linux 终端模拟器一键唤起 SSH / ADB 会话、`xdotool` / `wmctrl` 虚拟机窗口聚焦与全屏切换，以及基于每用户 `0600` 密钥派生 AES-256-GCM 的插件机密字段加密存储。

### 优化与修复

- **Linux 内存过量提交（Overcommit）与稀疏磁盘精确统计**：在默认启发式 `vm.overcommit_memory=0/1` 的无 Swap 大内存 Linux 工作站上按 `MemAvailable + SwapFree` 计算可分配客体内存（仅在 `overcommit_memory=2` 严格模式下读取 `CommitLimit - Committed_AS`），避免 32 GiB 无 Swap Linux 宿主机启动 16G macOS 虚拟机被误拦截；同时基于 `/proc/stat`、`/proc/<pid>/{stat,statm}`、`POSIX st_blocks * 512` 与 `pidfd_open(2)` 实现低开销实时监控、`.qcow2` 稀疏实际占用统计与进程退出监听。
- **跨平台界面自适应与双平台 CI 门禁**：前端自动根据宿主机系统展示 Linux KVM 状态诊断与修复指引（`usermod -aG kvm` / `modprobe`），在 Linux 下自动隐藏 Windows 专属的 Hyper-V 引导切换与 Exploit Protection ASLR 开关；GitHub Actions 新增 `Verify Linux x64` 编译测试门禁及 Windows + Linux 统一 `SHA256SUMS.txt` 发布流水线。

## v0.4.5 — 2026-12-13

### 新功能

- **QMP 内存级 0% CPU 极速暂停与毫秒级唤醒**：支持在不落盘、不关闭 QEMU 进程与显示窗口的前提下通过 QMP 原生 `stop` / `cont` 在内存中冻结与恢复客体 vCPU（宿主机 CPU 占用即刻降至 0%，零磁盘 I/O，毫秒级唤醒）；全线覆盖 macOS / Linux / Android 三大驱动、虚拟机详情页与舰队页快捷操作、`Ctrl+Enter` 一键唤醒、Windows 系统托盘菜单、命令行 `lemon-unr vm pause` / `vm unpause|wake` 以及 MCP `vm_pause` / `vm_unpause` 工具；采用原子 PID 侧车文件实现 O(1) 零 QMP 轮询争用状态识别，并在暂停态发起正常关机时自动唤醒后投递 ACPI 关机信号。
- **1:1 物理核 vCPU 线程级绑定与 I/O 线程隔离**：在原有进程级大小核亲和基础上，通过 QMP `query-cpus-fast` 动态获取每个客体 vCPU 宿主线程 ID 并调用 Win32 `SetThreadAffinityMask` 将其 1:1 锁定至独立物理核主线程（优先 P-Core，避开超线程同核争抢），同时将 QEMU I/O 与 Vulkan 辅助工作线程隔离至空闲核或非 LP-E 能效核；「处理器核心」弹窗新增开关（默认开启）并在 CPU 拓扑网格上实时标注 `v0` / `v1` 与 `I/O` 线程落点。
- **macOS Guest Tools 无损性能模式与一键还原**：在 `REIMSTOOLS` 工具盘内置兼容 SIP 与 `/bin/sh` 的 `Optimize-macOS-VM.command`（支持 `--minimal-ui` 精简动效并自动快照原始 UI 偏好）与 `Restore-macOS-Defaults.command`，一键无损关闭 Spotlight 全盘索引、系统睡眠与 22 项后台分析服务并可随时完整还原；macOS 虚拟机详情页连接面板同步提供「标准加速 / 精简动效 / 还原默认」切换、一键复制与一键自动键入。
- **Mac 真机视口分辨率预设与开发端口转发快捷模板**：在新建向导、图形设置弹窗及 CLI（`--resolution mbp14` / `mbp14@2x`）新增 `MacBook Air 13" / 15"`、`MacBook Pro 14" / 16"`、`iMac 24"`、`Studio Display` 与 `Pro Display XDR` 7 档真机视口预设（根据宿主机屏幕像素与 Windows 缩放倍率自动匹配 `Lemon vGPU` 2× Retina 帧缓冲或 1× 逻辑视口）；并在端口转发弹窗内置 `Web 3000`、`Vite 5173`、`Backend 8000`、`API 8080`、`Metro 8081`、`Expo 19000` 与 `VNC 5900` 一键模板。
- **内置 iOS 模拟器 MCP 工具桥（MCP 扩充至 54 项工具）**：面向 macOS 客体内的 Xcode iOS Simulator 新增 5 项专用 MCP 工具：`ios_sim_list`（直调 CoreSimulator `simctl` 列出运行时与模拟器状态）、`ios_sim_boot`（支持启动、关机、重置与 `unwedge` 一键清理卡死 `xpcproxy_sim` 进程）、`ios_sim_install`（含符号链接越界防护与 SSH `tar` 二进制流式推送宿主机 `.app` 包）、`ios_sim_launch`（支持应用启停、深链 URL 打开与 `SIMCTL_CHILD_*` 环境变量注入）以及 `ios_sim_screenshot`（自动压缩适配 `≤ 200 KiB` 视觉预算并附带空白帧诊断）。

### 优化与修复

- **4 GiB 持久化 Vulkan 着色器磁盘缓存与推荐日志级别**：自动在 `<DataRoot>/cache/shader-cache/{nvidia,mesa}` 建立 `0700` ASCII 安全缓存目录并向运行时子进程注入 4 GiB 持久化着色器缓存默认环境变量（不覆盖用户自定义环境变量），消除跨会话 Metal→Vulkan 管线重复编译卡顿；并在虚拟机设置与 CLI（`--log-level optimal`）新增「性能推荐」日志级别，降低高频 `info` 日志同步刷盘开销。
- **二维均匀网格空白帧检测升级**：将实时缩略图与 MCP 视觉截屏的空白帧采样升级为独立 `stepX × stepY`（`~64×64`）二维均匀网格，修复一维步长在竖屏移动设备画面与超宽带鱼屏分辨率下采样不均的问题。

## v0.4.4 — 2026-12-13

### 新功能

- **数据目录一键跨盘安全迁移**：在「偏好设置」支持直接将整个 `<DataRoot>` 数据目录迁移至新磁盘或新路径，全程执行跨目录冲突与空间校验、文件 SHA-256 完整性校验复制、暂存目录原子切换与源目录安全回收，并自动重写 macOS `reims-ctl` 注册表（`vms.toml` / `migrations.toml`）、Linux / Android QEMU 虚拟机配置（`vm.json`）、CoW `.qcow2` backing chain、Guest Tools 与插件状态中的路径引用。
- **可选 GitHub 国内加速镜像（默认关闭）**：在「偏好设置 → 网络与更新」新增可选 GitHub 下载加速开关，内置多组常用 HTTPS 加速预设并支持自定义前缀或 `{url}` / `{path}` 模板及一键连通性测速；仅作用于无鉴权只读 GitHub Release / Raw / Archive 资源下载，镜像异常或返回 `5xx` 时自动无缝回退直连。
- **按虚拟机窗口长宽比锁定**：在 macOS 虚拟机「图形与显示器」设置与 CLI `vm set --lock-aspect-ratio` 新增窗口长宽比锁定开关，配合具备 `window-aspect-lock` 能力的新版 `Lemon vGPU` 运行时原生锁定缩放比例，并在旧运行时或运行中切换时自动启用 Win32 `WM_SIZING` 实时比例约束（运行中单独切换免重启即时生效）。
- **引导资源经客户端网络层预取缓存**：新建、克隆、装机与更新 macOS 虚拟机设置前，自动按当前运行时的 `reims-util` 版本与 SHA-256 摘要经客户端 HTTP 栈（支持系统代理、DoH 与可选 GitHub 镜像）断点续传预取至运行时缓存目录，显著降低 `reims-ctl` 子进程直连 GitHub 超时失败的概率。

### 优化与修复

- **残留 Vulkan DriverStore 清单启动失败自动修复**：当 Windows 更新显卡驱动后旧版 DriverStore `.json` 清单文件仍残留在磁盘导致 `vkCreateInstance failed: Unable to find a Vulkan driver` 时，自动匹配同一驱动包的唯一有效新清单更新 `--gpu` 并重试启动；多同源显卡歧义时保留用户显式配置不误重置。
- **修复 Intel macOS QCOW2 磁盘恢复点面板隐藏问题**：正确剥离 `reims-ctl show` 在磁盘路径后附加的 `(qcow2, NVMe)` 格式说明后缀，恢复已装机 macOS 虚拟机的 QCOW2 快照恢复点管理面板（安装期与恢复模式下继续安全隐藏）。
- **QMP 挂起取消与并发关机生命周期加固**：挂起至文件失败或取消时自动清理未完成迁移状态并校验连接健康，同时增加虚拟机并发关机防重入守卫。
- **Packetbridge 写阻塞韧性与硬件识别增强**：物理网卡桥接遇到客体 RX 队列暂满导致 `0` 字节写超时时仅丢弃单帧而不关闭流通道；Windows Intel 混合架构新增 LP-E 低功耗能效核三层识别与绑核展示。
- **安全加固、自更新回滚与交互打磨**：加固插件 ZIP 解包、主题 CSS 清洗、Sidecar RPC 关闭封口、公网直连防私网/回环探测及诊断包敏感路径脱敏；应用自更新拉起新版本失败时自动回滚并清理残留 `.old` 备份；磁盘扩容后直接给出客体一键 APFS 分区扩展命令提示，并优化首次启动目录校验防抖与侧栏选中态样式。

## v0.4.3 — 2026-12-08

### 新功能

- **Android Guest Tools（ADB，免装伴生 App）**：在 Android 虚拟机详情页「连接与互通」新增完整的 ADB 工具面板，支持自动探测 `PATH` 与常见 Android SDK / `platform-tools` 目录、一键安装本地 `.apk`（自动授予运行时权限）、宿客双向文件互传（`/sdcard/Download/LemonShare` 并触发 MediaStore 刷新）、宿主机代理一键同步到 Android 全局 HTTP 代理（复用 `10.0.2.2` 本地代理中继并在运行中修改代理共享时自动同步）、Windows 宿主机时区同步，以及实时界面缩放（DPI）与横竖屏方向切换（自动 / 竖屏 / 横屏）。

### 优化与修复

- **完整适配新版 `Lemon vGPU`（`reims-ctl >= 2026-12-06` / `runtime-d9a69fa`）Windows QMP 套接字路径**：按 `reims-ctl` 的规范化目录路径 + FNV-1a64 规则自动发现 `%TEMP%\reims-ctl\<hash>.qmp`（保留对旧版 `<vmDir>\qmp.sock` 的自动兼容与重试动态重解析），修复更新最新 macOS 内核后安装向导一键输入命令报 `actively refused` 的问题，并同步恢复挂起/恢复、快捷键映射、运行中端口转发、桥接热切、截屏与 MCP 键鼠控制。
- **优化 macOS 离线装机体验（`install.sh` v5）**：复制 `SharedSupport.dmg` 改为 `.part` 原子写入并每 3 秒输出实时进度（MB / 百分比），二次运行时校验文件字节完整性；启动 `startosinstall` 前明确提示 macOS 26 进度条可能超过 100%（如 `103%–108%`）并短暂停顿封包，避免误判卡死关闭窗口。
- **优化 Linux / Android VirtIO 虚拟机磁盘与音频调度**：为 `virtio-blk-pci` 分配独立磁盘 I/O 线程（`iothread=io0`）减少高吞吐读写对主循环的阻塞，为 `virtio-sound-pci` 显式配置 48 kHz DirectSound 音频输出（避免 SDL 音频同步卡顿），配合最新 `virtio-f293eac` 运行时提升视频播放与桌面流畅度。
- **统一 VirtIO-GPU 运行时标签为 `Linux / Android`**：将「硬件内核」与创建向导中的 `Linux / 通用` 分类文案更新为 `Linux / Android · VirtIO-GPU` 与 `Linux / Android`。

## v0.4.2 — 2026-12-08

### 新功能

- **Android 镜像市场扩充多发行版官方源**：在原有 Bliss OS 与 Android-x86 基础上，新增 **Bass OS**（GitHub Releases，含社区版与远程 `.iso.sha256` 校验解析）、**Bliss OS 20（开发中）**、**LineageOS x86** 与 **PrimeOS** 官方源，全部支持直接下载与 SHA-256 / MD5 完整性校验。

### 优化与修复

- **修复 Windows 浅色/失焦状态下窗口出现 1px 纯黑边框的问题**：补全 Wails `CustomTheme` 在浅色与深色模式激活/失焦状态下的全部 12 项 DWM 配色，并在前端挂载与切换主题时同步更新原生窗口主题与背景色。
- **更新内置 Android 虚拟机窗口与任务栏图标**：替换嵌入的 `android.ico` 为含 8 档清晰分辨率的彩色 Android 图标。

## v0.4.1 — 2026-12-08

### 优化与修复

- **侧边栏「工作区」靠底固定与自定义排序**：将侧栏「工作区」固定在底部状态条上方（「运行中与置顶」自然占据上方区域并独立滚动），并支持工作区菜单项按住上下直接拖拽排序、点击「排序」后通过 `↑` / `↓` 按钮逐项微调、右键菜单上移/下移/恢复默认顺序与 `Alt + ↑ / ↓` 快捷键排序，结果自动持久化保存。
- **「虚机管理」原地直开虚拟机设置**：从「虚机管理」卡片或侧栏/总览右键菜单点击设置时直接原地弹出对应系统的设置弹窗（macOS / Linux / Android），不再先跳转至虚拟机详情页。
- **修复虚拟机详情页硬件指标卡片文字越界**：修复详情页「图形」等长文本指标卡片向两侧溢出的问题并收紧多列自适应布局，同时过滤标题副标中的空控制器占位符。

## v0.4.0 — 2026-12-08

### 新功能

- **多系统「镜像市场」、多版本并发下载与可配置分层镜像存储目录**：将侧栏「安装镜像」升级为「**镜像市场**」，支持 macOS（Apple 官方完整/恢复包）、**Linux（Ubuntu、Debian、Fedora、openSUSE）** 与 **Android（Bliss OS、Android-x86）** 官方源在线目录实时拉取、HTTP Range 断点续传与 SHA-256 / MD5 校验；为不同 macOS 版本引入独立目标锁与隔离缓存目录，支持多系统与多版本真正并发下载；顶栏刷新按钮前新增点击式「**正在下载**」实时进度浮层，并增设「**市场 / 本地**」液态玻璃切换与一键「新建虚拟机」联动（新建向导将「安装镜像」置于首位并优先自动选中已下载镜像）；在「偏好设置」新增「**默认镜像存储位置**」（默认 `<DataRoot>/images`，按 `macos/`、`linux/<发行版>/<版本>/`、`android/<系统>/<版本>/` 分层存放并向后兼容历史 macOS 缓存）。
- **多系统桌面工作台与虚拟机详情页全面重构（Studio Bento × Liquid Glass 风格与 6 套双模式配色）**：全面重构工作台导航、首页、舰队页与虚拟机详情页，采用纯 CSS 高光微网格液态玻璃卡片与胶囊控件（零 `backdrop-filter`，保持 WebView2 稳定软件合成），内置 **晴空钴蓝（Cobalt）**、**青柠活力（Lemon）**、**极光紫韵（Aurora）**、**翡翠清透（Emerald）**、**日落暖橙（Sunset）** 与 **石板墨灰（Graphite）** 6 套双模式配色（12 种亮/暗视觉方案，支持顶栏一键切换与设置页预览，兼容第三方主题插件）；新增宽屏「**虚机管理**」舰队页（按已接入驱动动态展示系统分组、卡片/表格双视图、可视区域节流实时缩略图、竖屏手机适配与右键菜单）与「**主机总览**」仪表盘；虚拟机详情页重构为全宽 Bento 舞台卡（按系统着色的网格预览视口 + 硬件 KPI 指标条 + 连接/恢复点/技术信息双栏 Bento 工作区）；侧栏调整为「运行中与置顶」置顶 + 统一四字「工作区」导航（`主机总览` / `虚机管理` / `镜像市场` / `硬件内核` / `插件扩展` / `偏好设置`）并新增全局 `Ctrl+K` 命令面板。
- **Lemon-UNR MCP 服务完整支持 Linux 与 Android（47 项工具）**：在 Linux / Android 设置弹窗补齐「允许 AI 操作此虚拟机」协作授权与 DPAPI 解锁密码设置；为 VirtIO-GPU 3D（Venus/VirGL）虚拟机接入 DPI 感知的 DWM 实时抓屏回退，统一 `qmp.SocketPath` 读取 `state.json` 兼容深目录与中文路径；`vm_list` / `vm_get` / `vm_clone` / `guest_status` / `host_info` 完整透出多系统 `driver_id`、`os_kind`、`capabilities`、`adb_port`、`iso_path` 与 `qemu-virtio` 运行时信息；新增 `vm_attach_iso` / `vm_eject_iso` 支持 Linux/Android 装机 ISO 持久化挂载、运行中 QMP 热换与装机完成后弹出（macOS 仍维持人工确认红线）；并新增 Android 原生 ADB MCP 工具集（`adb_status`、`adb_shell`、`adb_push`、`adb_pull`、`adb_install`）。
- **Android（x86-64）虚拟机支持（Phase 2）**：新增 `builtin.driver.qemu-android` 内置驱动档案（复用 `qemu-virtio` 运行时，面向 Bliss OS / Android-x86 / AOSP x86-64），默认启用 VirGL OpenGL ES 3.2 硬件加速（可选实验性 Venus 与安全 2D）、`virtio-tablet-pci` 触控与独立多分辨率 Android 窗口/任务栏图标（`android.ico`）；创建向导与设置弹窗支持横屏平板（`1280×720` / `1920×1080`）与竖屏手机（`720×1280` / `1080×1920` / `540×960`）预设，自动分配并转发宿主机回环 ADB 端口（`127.0.0.1:<port> → 5555`，纳入全应用端口冲突检测），提供免本机 `adb` 依赖的原生 ADB `CNXN`/`AUTH` 实时连通探测、一键打开 ADB 终端、CoW 克隆自动隔离 MAC/ADB 端口以及 CLI `--driver android` / `--adb-port` 参数支持。
- **Linux 虚拟机宿主能力全量对齐**：接通 CPU 亲和（大小核绑核）与 EcoQoS 设置、排障支持包自动采集 Linux `qemu.log` 与 `qemu-virtio` 运行时信息、Windows 10 `-no-reboot` 冷重启补偿机制、既有 Linux 虚拟机目录就地导入（`vms-registry.json`），以及全套 CLI 子命令（`vm create --disk/--disk-mode/--disk-cache`、`vm snapshot`、`vm clone`、`vm logs`、`vm import`、`vm suspend`/`resume`/`discard-suspend`）。
- **Linux 磁盘缓存、显示多屏、热插拔光驱与 Safe 2D 挂起/恢复**：在创建向导、设置弹窗与 CLI 新增磁盘 I/O 缓存策略（默认 / 回写 / 直通 `aio=native` / Unsafe）、VirtIO-GPU 初始分辨率（`xres`/`yres`）、1–4 路多显示器（`max_outputs`）与全屏启动（`-full-screen`）；支持运行中通过 QMP 热换/弹出安装 ISO，并在安全 2D 模式下启用实时 VMState 挂起与恢复。
- **Linux 高级网络与共享设置**：Linux 设置弹窗「存储与网络」接入 Npcap 物理网卡桥接与运行中热切出口（桥接模式下自动挂接独立 `reimstools-net` 管理网卡保障 Guest Tools 连通）、自定义 SLIRP 端口转发（运行中 QMP 热生效 + 持久化）、宿主代理中继、自定义共享文件夹与只读 Windows 盘符共享。
- **Linux Guest Tools 能力扩展（v24）**：新增 `systemd-inhibit` 防休眠守护、回环 UDP `127.0.0.1:15353` 宿主机 DNS 转发器及启停脚本（虚拟机页直接开关与查看状态）、宿主代理自动同步（`proxy.env` + Shell RC 托管块 + GNOME/KDE 代理设置）、自定义共享目录与 Windows 盘符自动写入 GTK 文件管理器书签，以及面向 KDE Plasma（Dolphin）、wlroots（Hyprland/Sway）与 X11（`xdotool`/`xprop`/`XdndSelection`）的多桌面双向拖放回退链路；弹窗内新增「挂载工具盘」支持运行中热更新。

### 优化与修复

- **硬件内核默认更新通道开启「接收 Alpha 版」**：新安装与未显式锁定稳定通道的配置默认开启 Alpha 运行时更新通道，方便开箱拉取最新 `reims-vgpu` 与 `qemu-virtio` 构建（仍可在「硬件内核 → 更新通道」手动切回稳定版）。
- 对齐 Linux / Android「图形与显示器」设置及新建向导分辨率选择样式与 macOS 一致：改用带屏幕比例示意图（支持横屏与竖屏手机轮廓）、自动匹配像素预览与原生标识的 `OptionCards` 卡片选择器（设置弹窗支持自定义 `宽 × 高` 输入与校验）；将 Android 默认分辨率改为自动适配宿主高分屏，并在虚拟机页新增基于 ADB 的实时界面缩放（DPI：`默认` / `200` / `240` / `320`）快捷切换。
- 修复 Windows 150% 等非 100% DPI 缩放下虚拟机预览缩略图画面未铺满（仅覆盖左上角区域）的问题：捕获目标窗口时在锁定 OS 线程中匹配其 DPI 感知上下文，按物理客户区尺寸完整截取。
- 修复 Linux 虚拟机在无边框全屏启动与高 DPI 窗口模式下初始分辨率偏低、边缘被裁切的问题：向 QEMU 子进程注入 `SDL_WINDOWS_DPI_AWARENESS=permonitorv2`，默认分辨率在全屏下自动匹配主屏原生像素，在高 DPI 窗口模式下自动按宿主缩放倍率适配工作区。

## v0.3.0 — 2026-12-07

### 新功能

- **Linux 3D 虚拟机支持与多平台运行时（Phase 1）**：新增内置 `qemu-virtio` 运行时种类与统一通用 QEMU 驱动引擎（`internal/driver/qemu` + `builtin.driver.qemu-linux`），支持 VirtIO-GPU **Venus（Vulkan 1.4）** / **VirGL（OpenGL 4.6）** / 安全 2D 模式切换、UEFI（OVMF）与 Legacy BIOS、Cloud-Init `cidata.iso` 自动初始化、停机快照、`qemu-img` 扩容（含相对增量 `+5G`）与空间回收、CoW 秒级派生以及全套 CLI 子命令路由。
- **Linux 创建向导与设置弹窗对齐 macOS**：升级新建向导为 5 步向导（支持安装镜像 ISO、云镜像导入、已有磁盘与空白磁盘 4 种来源、实时校验与等效 CLI 预览），并将 Linux 设置弹窗升级为与 macOS 一致的 6 分类分栏布局（脏标记、逐项重置与 `Ctrl+S` 保存）。
- **Linux Guest Tools（`LEMONTOOLS.iso`）与双向剪贴板 / 拖拽**：新增纯 Go 生成的 `LEMONTOOLS.iso` 及 Python 3 Linux Guest Agent（支持运行中 USB 热插拔与一键安装/卸载），提供文本/PNG 图片/文件双向剪贴板同步、`~/Lemon-Shared` 双向同步与 WebDAV 地址；针对 GNOME Wayland（Mutter）新增无窗口 Wayland 协议探针并内置原生 GNOME Shell 45–50 扩展 v2（`org.lemonunr.GuestClipboard`），彻底消除 `wl-clipboard` 在 Dock 上反复弹窗闪烁，同时支持 **Linux → Windows 原生拖拽出宿主机** 与 **Windows → Linux 按鼠标落点智能投递**（直达已打开的 Nautilus 文件夹、终端当前工作目录或本地化桌面 `~/桌面` / `~/Desktop`）。
- **实时 3D 缩略图与每系统独立窗口图标**：Windows 下通过 DWM `PrintWindow` 捕获 VirtIO-GPU 3D 窗口实时画面用于 VM 预览缩略图与截图；新增 `internal/osicons` 内嵌多分辨率 Linux 图标并通过跨进程 `WM_SETICON` 与 `LEMON_VM_ICON` 环境变量为运行中的 Linux QEMU 窗口与任务栏设置独立图标。
- **本机页运行时按平台分类与 `Lemon vGPU` 品牌统一**：本机页「运行时」拆分为 **macOS · Lemon vGPU**、**Linux / 通用 · VirtIO-GPU** 与 **更新通道** 三个分组卡片，区分各平台激活与备选版本，并将界面中的 macOS vGPU 显示文案统一为 `Lemon vGPU`。

### 优化与修复

- 修复 Linux 虚拟机同时挂载安装 ISO 与 Cloud-Init `cidata.iso` 时在 Q35 AHCI 总线上冲突导致启动立即退出的问题（显式隔离 `bus=ide.0` 与 `bus=ide.1`），并将启动健康检测升级为 QMP 就绪探测以完整透传大内存 VM 的早期启动日志。
- 删除虚拟机时同步清理缓存缩略图文件，避免同名重建显示旧截图；修复 Linux 创建向导切换安装来源时 Cloud-Init 开关黏滞的问题。
- 隔离 macOS `Ctrl → Cmd` 快捷键重映射目标，避免劫持 Linux `Ctrl+C` / `Ctrl+V`；非 macOS 虚拟机键入 Unicode 文本改用 `Ctrl+V` 粘贴并清理 SSH 引导与拖放浮层中的 macOS 残留文案。
- 修正 Linux 运行时 `qemu_version` 版本号缺少 `QEMU` 前缀以及缺失运行时提示显示原始 kind 标识的问题。

## v0.2.18 — 2026-12-07

### 修复

- 修复 Windows 下点击「显示窗口」可能无反应的问题：改用与全屏切换一致的 `ProcessDisplayWindow` 定位真实虚拟机显示窗口（排除 0×0 / 辅助 / owned 窗口，并兼容缩小至 `320×200` 的窗口回退），自动将落到屏幕外的窗口居中拉回最近显示器工作区，补充 `AllowSetForegroundWindow` 与 Z-order 抬升兜底，并在轮询缓存尚未刷新或虚拟机重启换 PID 时自动回退实时 PID 查询。

## v0.2.17 — 2026-12-06

### 新功能

- 新增日志栏「导出排障包」与诊断结果弹窗：自动分析常见启动/显卡/内存/磁盘异常并给出排查摘要，支持一键将 `.zip` 排障包复制到系统文件剪贴板（可直接粘贴到聊天或 Issue）以及在资源管理器中定位文件；复制大段日志时主动引导导出脱敏排障包，避免超长文本刷屏。
- 新建向导新增可选的离线「首启预配置（跳过设置助理）」能力（`REIMSPROV`）：在离线或本地安装器模式下，通过纯 Go 生成 XAR `provision.pkg` 与 PBKDF2-SHA512 哈希（明文密码不落盘），自动创建本地管理员账户、跳过 macOS 设置助理与键盘识别向导、可选预装 Reims Guest Tools，并在退出恢复模式或删除虚拟机时覆零清理预配置盘。

### 优化与修复

- 支持共享读模式打开正在被 QEMU 占用的日志文件，并对超大日志按头尾有界截断，避免导出排障包时被文件锁阻塞或体积膨胀。
- 扩展日志导出与脱敏覆盖范围：补充 `uuid`、`system_uuid`、`rom`、JSON 字段及 Windows 路径中用户名的脱敏处理，并忽略无害的 `metal2vulkan-degrade-*` 精度提示。
- 补全控制台按键发送对 `shift_l`、`ctrl_l`、`alt_l`、`option_l`、`option_r` 修饰键别名的兼容支持，并在导入旧目录时自动迁移历史预配置 sidecar 文件。

## v0.2.16 — 2026-12-06

### 新功能

- 运行时源全面切换至独立仓库 `lemon-casino/vgpu`（内置 `vendor/qemu/`），配套新版运行时解锁 `--disk-cache` 磁盘缓存策略（默认 / 回写 / 直通原生 AIO / 无刷新）及 Windows 原始磁盘与分区（`\\?\Volume{...}`、`\\.\PhysicalDriveN`）就地直通支持。
- 新增按显示器自动匹配 HiDPI 分辨率模式：在新建向导、设置弹窗、窗口/无边框热切与宿主机屏幕变化时自动同步最佳分辨率。
- 新增可选内置插件「macOS 应用窗口」（`builtin.app-window`），支持以独立窗口会话形式访问和管理虚拟机内应用。
- 新增 Npcap 物理网卡桥接与运行中热切网络上行能力（`builtin.network.npcap-bridge`），支持在共享 NAT 与物理桥接间平滑切换。
- 增强宿主机与运行时管理能力：新增 Hyper-V 启动项开关门禁（支持开启/关闭、待重启撤销与 HVCI 提示）及 QEMU Windows ASLR 自动保护检测与开关。
- 升级 Guest Tools 至 Agent v23，新增基于 WebDAV 的双向文件剪贴板同步，并保留与增强宿主修饰键/快捷键重映射和全局热键引擎（含全屏热键与窗口快捷键防冲突）。

### 优化与修复

- 移除历史旧运行时仓库回退源，客户端默认仅对接 `lemon-casino/vgpu`（保留 `LEMON_UNR_RELEASES_REPO` 环境变量覆盖能力）。
- 同步上游桌面端与运行时状态判定修复（同版本修订匹配、隐藏弹窗快捷键阻塞修复、长弹窗滚动布局与多语种本地化完善）。

## v0.2.15 — 2026-12-03

### 优化与修复

- 运行时下载改为并发查询 `lemon-casino` 与官方运行时仓库，自动选取最新版本，提升运行时获取的及时性与可用性。

## v0.2.14 — 2026-12-02

### 新功能

- 新增内置 Lemon-UNR MCP 服务（`builtin.mcp`）与 Computer Use 桥接（`builtin.computer-use`）：基于 pluginApi 1.1.0，提供 40 个虚拟机/图形界面/Guest Tools/SSH/测试工具与 4 个虚拟机资源模板，支持 DPAPI 加密的配置项和可选的 127.0.0.1 Streamable HTTP 传输。
- 原生兼容 LCode MCP：支持 MCP 2026-07-28 协议（server/discover、SEP-2549 的 ttlMs/cacheScope、serverInfo `_meta`）与 2025-11-25 至 2024-11-05 旧版协商；工具注解适配写入模式自动批准与只读并发，指令不超过 512 字符、内联 JPEG 视觉预算不超过 200 KiB，并可一键安装 GUI/CLI 配置到 `~/.lcode/cli/config.json`。

### 优化与修复

- 同步上游改进：SetupAPI 按活动 GPU 过滤、无边框/窗口化原生显示预设、HFS+ 8 KiB 目录节点、filelock 与运行时回滚及 CoW 派生盘保护、可续传下载与插件市场/主题安全生命周期、区域占位符警告降级。
- 从插件市场目录移除 es-ES、ar-SA、wallpaper-studio 及上游 reims.agent 条目。

## v0.2.13 — 2026-12-02

### 新功能

- 新增 SSH 22 端口交互式配置引导弹窗：按提示完成端口放行与连接准备，并在需要重启时给出待重启提醒。

### 优化与修复

- Guest Tools 新增安装/更新引导弹窗，合并待处理状态，并规避 Windows 磁盘占用导致更新失败。
- 修复虚拟机拖出到 Windows 桌面时落点坐标丢失的问题，保留原始拖放位置。

## v0.2.12 — 2026-12-02

### 新功能

- 新增嵌套虚拟化开关：在 WHPX 提供 VMX 的宿主上让 macOS 客体运行自己的虚拟机，按虚拟机保存设置并在冷启动时生效。
- 新增客体系统时区同步：可在设置中跟随宿主或选择固定时区，经 Guest Tools 即时应用到 macOS，并给出授权与升级命令提示。
- 新增宿主 DNS 代理：支持「宿主系统解析器优先、DoH 兜底」与「全量 DoH 加密上游」两种模式，内置 AliDNS、DNSPod、Cloudflare、Google 预设及自定义地址，并提供测试查询与状态提示。
- 同步上游挂起/即时恢复的兼容身份轮换：按运行时清单中的挂起兼容 ID 校验派生链，避免跨运行时恢复不匹配。

### 优化与修复

- 补充 `NOTICE.md` 开源合规说明，并完善设置页在嵌套虚拟化不可用、时区同步失败与 DNS 配置异常场景下的提示。

## v0.2.11 — 2026-12-02

### 新功能

- 虚拟机窗口支持从宿主拖拽文件到客体共享目录，并修复客体到宿主的拖出链路。
- 启动后自动检查 SSH 22 端口并给出可连接提示，配合一键终端与 VS Code 远程连接。
- 新增运行中虚拟机窗口的全屏切换、1.5x HiDPI 缩放与窗口关闭行为配置。
- 新增宿主机内存与页面文件监控，辅助排查内存叠加与页面文件配置问题。
- 与上游改进保持同步：Intel WHPX 挂起/即时恢复、OpenCore SMBIOS 身份轮换、自定义共享文件夹及 Vulkan ICD 发现。

### 优化与修复

- 修复虚拟机与宿主之间双向拖放文件在部分场景失效或重复的问题。
- 改进设置弹窗、退出流程与状态栏展示，统一中英文文案与许可信息。
- 同步上游网络、输入与快捷键翻译改进，优化安装引导与显卡兼容性提示。
- 构建与发布流程切换至 `lemon-casino/UNR`：客户端 release、滚动开发版与 CI 均在新仓库运行。

## v0.2.10 — 2026-11-30

### 新功能

- 插件市场默认索引切换至 `reims-go/plugins` 组织仓库并新增 jsDelivr CDN 备选镜像自动回退；新增内置 `ed25519` 公钥环验签机制（`internal/plugin/keyring.go`）与 `reims-go plugin pack` 打包签名命令（自动执行静态门禁、生成 `SHA256SUMS` 与可选 `SHA256SUMS.sig`）。

### 优化与修复

- 修复虚拟机键盘打字时偶发字符重复/错序（如 `ABC` 变为 `ABCC`/`ABCAC`/`ABCAB`）及中文拼音首字连发（如 `h` 跳出两个 `h` 变为 `h好的`）的问题（[#14](https://github.com/Nwflower/Reims-Go/issues/14)）：在运行时补丁中改用 `WM_CHAR` 硬件扫描码区分物理与非物理字符，并在客户端按能力门控 `REIMS_GO_INPUT_URL`（同时受「宿主输入服务与 IME 桥接」插件开关控制），使已安装 `runtime-3731afd-p3` 的用户升级应用后即可直接恢复。
- 修复标题栏菜单切换闪烁与浮层焦点提示竞争问题（[#16](https://github.com/Nwflower/Reims-Go/pull/16)）。
- 将界面繁体中文（`zh-TW`）语言标签调整为更中性的表述。

## v0.2.9 — 2026-11-30

### 新功能

- 全新多语种与本地化架构（i18n / L10n v2，来自 [#10](https://github.com/Nwflower/Reims-Go/pull/10)）：重构 7 域语言目录、零依赖 ICU 复数/格式引擎与区域回退链，支持系统语言自动跟随与完整第三方语言包插件协议（新增 `reims-go plugin locale init|check` 工具链）；全面本地化系统托盘、文件选择器及高 DPI 悬浮安装引导，并为错误信息加入错误码与自动脱敏诊断详情。
- 应用内更新新增通道切换：「关于」页支持选择 `stable`（正式版）、`alpha`（测试版）或 `dev`（开发构建）更新通道；切换至测试通道更新时自动保留上一版本备份以便随时回滚。
- 完善插件静态安全准入与插件市场能力：
  - 新增统一静态安全扫描与硬拦截门禁（`internal/plugin/scanner.go`）：拦截 L1/L4 插件夹带可执行文件或系统脚本、L3 插件未声明二进制、SVG `<script>`/`on*`/`javascript:` 主动内容、主题/交互脚本宿主逃逸（`window.go`/`window.runtime`/`eval`/`Function`）及未声明网络调用；针对 L3 Sidecar 原生程序如实声明完整 Windows 账户权限并展示可执行文件 SHA-256 与通俗能力说明。
  - 新增惰性插件市场客户端（`internal/plugin/market.go`）：支持静态远程 `index.json` 拉取（环境变量 `REIMS_GO_PLUGIN_MARKET_URL` 自定义镜像或离线模式）、内存/磁盘双层缓存与内嵌离线兜底、软撤回（`withdrawn`）拦截与替代提示、下载前 `engines`/`platforms` 兼容预检与 SHA-256 强校验。
  - CLI 新增 `reims-go plugin search`、`reims-go plugin update`、`reims-go plugin install <id>` 及支持 `.zip`/`--json` 三段式安全报告的 `reims-go plugin doctor`；界面「插件」页新增「插件市场」标签页、本地包导入前静态安全报告弹窗与已安装插件安全扫描入口。
- 支持清理未激活的旧版便携运行时：在「内核」页及命令行均可一键删除不再使用的历史运行时以释放磁盘空间。
- 新增宿主侧 CoW backing 链深度体检（无须提权）：当虚拟系统盘 CoW 派生链深度 ≥ 2 层或父镜像缺失时，在 `reims-go doctor`、宿主机体检及虚拟机详情/存储设置页一致展示提示。
- 「关于」页新增第三方开源许可证查看器，随应用内置完整第三方开源许可证文本。
- 新增三层系统盘小文件 I/O 基准与采样工具套件（`scripts/io-bench/`：`darwin/amd64` 客体基准、QMP `query-blockstats` / 延迟直方图采样与语言无关 Windows `PhysicalDisk` 计数器采集），`internal/qmp` 补充通用 `Query` 与块层统计查询方法。

### 优化与修复

- OpenCore 引导阶段新增对 FileVault 预启动界面鼠标与数字键盘输入的支持（[#6](https://github.com/Nwflower/Reims-Go/pull/6)）。
- 修复新建虚拟机向导中下载 macOS 安装包时与「安装包」页进度不同步的问题（[#13](https://github.com/Nwflower/Reims-Go/pull/13)）。
- 修复虚拟机重启流程：重启前等待 QEMU 进程完全退出并回收已提交内存，避免连续重启时内存占用叠加或启动失败。
- 统一 `qcow2` 建盘选项来源：空间回收（`CompactDisk`）与 CoW 派生（`CreateCoWOverlay`）自动读取源镜像的 `compat`、`cluster_size`、`lazy_refcounts`、`extended_l2`、`refcount_bits` 与 `compression_type` 并原样透传，导入转换统一使用与上游一致的默认选项。
- 移除已停用的 GitCode 运行时镜像同步与下载源，并加固多语种插件信任边界、敏感信息脱敏、WCAG 对比度与窄窗口布局。

## v0.2.8 — 2026-11-29

### 优化与修复

- 修复 Windows 10 22H2 等环境下系统自带 `tar.exe` 缺少 `zstd` 解压器导致在线下载或导入本地 `.tar.zst` 运行时包失败的问题（[#5](https://github.com/Nwflower/Reims-Go/issues/5)），改为内置纯 Go 解压 `.tar.zst`。
- 新增真实 Vulkan 1.3 能力探测与显卡兼容性分级：启动器与 `reims-go doctor` 直接通过 `vulkan-1.dll` 核验 Vulkan 版本、PCI ID 与必需扩展，自动标记不满足门槛的老显卡及 Windows 下存在上游黑屏/设备丢失风险的 AMD Vega/Polaris（[#4](https://github.com/Nwflower/Reims-Go/issues/4)）与 RX 6600 XT 型号，并在向导与设置页支持一键改用 `VMware SVGA`。
- 修复 `ClassifyGPU` 对 AMD 核显（`AMD Radeon Graphics` / `680M/780M/890M` / `Vega`）与 Intel Core Ultra 集成 Arc 显卡的识别，过滤已失效的注册表 ICD 路径；新建虚拟机默认显卡改为 `auto`，避免升级显卡驱动后因 `DriverStore` 路径变化导致配置失效。
- 启动虚拟机前预先检查 WHPX 虚拟化平台状态，未开启虚拟化时给出明确中文/英文指引，不再因 QEMU 返回 `-ENOSPC` 误报磁盘空间不足；同时识别启动日志中的 `ERROR_DEVICE_LOST` 与 Vulkan 门槛拒绝并在排障包中记录 GPU 诊断结论。

## v0.2.7 — 2026-11-29

### 新功能

- 全新插件系统上线：新增独立「插件」页面与 `reims-go plugin` 命令行工具，支持内置扩展实时启停、本地插件包导入、开发者目录热重载与安全模式恢复（`--safe-mode`）。
- 新增可选内置插件「虚拟机窗口安装引导」（`builtin.install-guide`，来自 [#3](https://github.com/Nwflower/Reims-Go/pull/3)）：在虚拟机窗口旁悬浮展示离线安装、在线恢复与内置恢复分步引导，支持一键键入命令、退出恢复模式并重启续接、折叠及跟随明暗主题；停用后零残留回退为主界面内置恢复卡片。
- 新增应用内自动更新与独立「关于」页面：自动检查正式版更新，支持在侧栏更新卡片或关于页中下载、续传、`SHA256SUMS.txt` 强校验并一键替换重启；原程序若保留发布文件名则自动更新为新版本名称。
- 支持主题插件热重载、配色方案编辑器与 UI 契约校验，并支持通过插件扩展多语种语言包。
- 首次启动自动跟随系统语言，新增英文 README，标题栏菜单补充交流群入口。

### 优化与修复

- 内置核心整合为始终启用的 `builtin.core`（保留 WHPX 降级与 Win10 冷重启排障开关）；Guest Tools 传输服务、剪贴板互通、宿主输入服务与窗口安装引导均可独立启停，停用后彻底停止监听与后台钩子。
- 修复 Windows 回调泄漏，新增 WebView2 界面健康看门狗与崩溃恢复提示，并加固插件与运行时内部处理逻辑。
- 本地化配置校验与 CLI 错误提示，清理文档结构与残留草稿。

## v0.2.6 — 2026-11-29

### 新功能

- 可为每台虚拟机单独指定使用的 CPU 核心（自动、全部核心、性能核、避开低功耗核或自定义），运行中修改立即生效。
- 虚拟机停机后可创建、回滚和删除恢复点。
- 新增 SSH 快捷操作：记住用户名，一键打开终端、写入 `~/.ssh/config` 或用 VS Code 远程连接。
- 运行中可一键把虚拟机窗口带到前台，或复制当前全分辨率截图到剪贴板。
- 把文件拖进应用窗口即可直接传到虚拟机的共享文件夹。
- 可在标题处直接给虚拟机起一个显示名称，底层目录和命令名保持不变；宽窗口下预览与配置信息并排显示。
- 新增标题栏菜单和侧栏折叠（`Ctrl+B`），侧栏虚拟机支持右键菜单，底部状态栏更简洁。
- 系统托盘菜单改版：每台虚拟机有独立子菜单和状态圆点，跟随 Windows 浅色/深色主题，截图和后台出错时弹出系统通知。
- 侧栏和未截屏预览按 macOS 大版本显示对应图标；「安装包」页按大版本归组并折叠旧版本，加载失败可直接重试。

### 优化

- 虚拟机页按状态突出主要操作，并把实时负载、磁盘和 Guest Tools 状态收进摘要区。
- 生成 4K 屏幕预览的内存占用大幅下降，删除虚拟机或长时间运行后及时清理后台资源与过期任务。
- 界面各页面和弹窗改为按需加载，减少无谓刷新和显卡开销。
- 修复空间分布统计，正确计入虚拟机文件以及数据目录中的其余数据。
- Reims-Go 本体开源协议由 MIT 变更为 Apache-2.0；发布时同时提供 `.zip` 压缩包和独立 `.exe`。

## v0.2.5 — 2026-11-29

### 新功能

- 运行时下载与更新检查新增 GitCode 国内镜像源，默认自动优先 GitHub 并在不可达时自动切换 GitCode。
- 桌面外壳视觉与交互升级：精简 VM 主页为 Studio Display 预览、2×3 图标规格卡、单行连接分组与可一键复制的技术信息；支持日志抽屉顶部拖拽调整高度。
- 侧栏「宿主与运行时」改称「内核」，将应用配置拆分为独立「设置」标签页（新增浅色 / 深色 / 跟随系统外观切换）。
- 底部状态栏空闲时实时展示宿主机内存占用百分比、可用内存、数据盘剩余空间与运行中虚拟机数量。

### 优化与修复

- 内嵌开源 Inter Variable 字体并按 Windows DirectWrite 特性显式映射多字重中文字体栈，修复默认字重偏轻与中英文混排断层问题。
- 修复 GitCode API 将 alpha 运行时预发布返回为 `prerelease=false` 导致稳定通道误报新版本的问题。
- 遵循 Windows 系统代理配置并在 GitHub API 触发限流时自动回退网页解析，下载检查失败时提供一键重试。
- 按实际图形后端（`reims-vgpu` / `vmware-svga`）显示准确的虚拟机窗口快捷键提示。

## v0.2.4 — 2026-11-29

### 新功能

- 分辨率选项新增「全屏」，原来单独的全屏开关并入其中。
- HiDPI 分辨率标出实际显示大小，例如「看起来像 1280 × 800」。
- 宿主页显示 Windows 处理器计划（程序优先或后台服务），并可一键以管理员身份打开设置。

### 优化

- 分辨率推荐按 macOS 实际进入 HiDPI 的条件判断，只列出放得进屏幕的尺寸；进不了 HiDPI 时会说明怎么办。
- 虚拟机自己关机或退出后，界面立即显示已停止，不再最多等 5 秒。
- 设置页能正确读出已保存的分辨率、显示器数量、VMware SVGA 显卡后端和不限时的关机等待。
- 显示器数量改成多块后可以再改回 1。

## v0.2.3 — 2026-11-28

### 新功能

- 命令行并入 `reims-go.exe`：双击打开界面，带子命令即在终端运行，不再单独提供命令行版。
- 从命令行启动的虚拟机交给 Reims-Go 界面托管，界面没开时自动在托盘后台运行，同样有剪贴板、共享目录和 Win10 自动冷重启。
- 同时只运行一个 Reims-Go，再次双击会唤出已打开的窗口。
- 可把 Windows 本地磁盘只读共享给 macOS，每台虚拟机单独开启，默认关闭。

### 优化

- 虚拟机页面在后台查询虚拟机状态的次数减少约八成。
- 屏幕缩略图生成更快、改为每 15 秒刷新，虚拟机窗口在前台时暂停截图，减少对虚拟机的打扰。
- 命令行启动失败时直接显示原因。

## v0.2.2 — 2026-11-28

### 新功能

- Guest Tools 2.0：支持图片剪贴板，共享目录可直接挂载到 macOS。
- 可向虚拟机发送中文和 emoji，宿主机输入法也能直接输入到虚拟机。
- 系统托盘驻留，关闭窗口后最小化到托盘，可从托盘启停虚拟机。
- 一键开关 macOS 防休眠。
- 详情页实时显示虚拟机的 CPU、内存、磁盘占用和运行时长。
- 详情页显示虚拟机屏幕缩略图。
- 按显示器分辨率和缩放推荐 HiDPI 分辨率。
- 可预设 macOS 系统语言，恢复模式和设置助理不再总是英文。
- 虚拟磁盘支持停机扩容和回收未用空间。
- 可切换音频后端，并检查宿主机的播放和录音设备。
- 设置面板改版为 macOS 系统设置风格，改动可逐项撤销。
- 运行时候选通道改名为 alpha，每天自动从上游构建。

### 优化

- 截取缩略图改用更快的格式，截图时虚拟机的卡顿大幅减少。
- 运行中虚拟机的状态识别更准确，相关提示和保护恢复正常。

## v0.2.1 — 2026-11-28

### 新功能

- 离线装机辅助盘自动完成抹盘和安装命令，装机不用手敲长命令。
- 一键进入或退出恢复模式，可挂载离线镜像或下载在线恢复镜像。
- Guest Tools：宿主机与 macOS 之间双向剪贴板和共享文件夹。
- 已关机的虚拟机可秒级派生出独立副本。
- 新建虚拟机时可导入 VMDK 或 RAW 磁盘。
- 一键导出已脱敏的排障日志包。
- 宿主页显示当前版本并检查更新。

### 优化

- 新建虚拟机默认使用 NVMe 磁盘，旧虚拟机可一键升级。
- 绑核支持三层大小核，虚拟 CPU 多于性能核时自动避开低功耗核。
- Win10 冷重启使用的控制通道只在本机可见，虚拟机内无法访问。
- 数据目录在外置盘、网络盘或内存负载过高时给出提示。
- 临时文件全部放在数据目录里，不再写入 C 盘。

## v0.2.0 — 2026-11-28

### 新功能

- 默认用离线安装包装机，装机引导精简为三步。
- 新增「安装包」页面，可下载、暂停、续传和删除离线安装包。
- 按 Windows 实际可用内存推荐内存大小，新建、修改和启动前都会检查。
- 首次启动时先检查 WHPX、显卡和内存，再安装运行时。
- 新建助手增加确认页，创建改在后台进行。

### 优化

- 宿主页去掉重复信息，运行时合并为一个列表。
- 新建时虚拟机重名会提前提示。
- 运行时版本列表缓存 10 分钟，避免触发 GitHub 访问次数限制。

## v0.1.0 — 2026-11-28

### 新功能

- 首个版本：单文件桌面应用，在 Windows x64 上运行带 GPU 加速的 macOS 虚拟机，无需自己编译。
- 虚拟机列表、启动和关机、分类设置面板与分步新建助手。
- 离线安装包下载，支持暂停和续传。
- 运行时在线安装，分稳定版和候选版两个通道。
- 宿主机体检，虚拟机启动后自动绑定到性能核。
- Win10 上虚拟机内部重启时自动冷重启。
