# 路线图（Roadmap）

> Lemon-UNR 的规划从真实用户任务出发：先让用户在 Windows 上顺畅装到桌面、稳定用于日常开发、改坏环境可回退，再按需补齐进阶开发工作流。

## 口径说明

- **已实现**：代码或脚本已合并进主分支并随版本发布，不代表已覆盖所有 Windows 版本、显卡和 macOS 版本的真机组合。
- **真机验收**：需要在明确记录的 Windows、GPU、运行时和 macOS 组合上完成端到端任务验证；单元测试和 CI 编译通过不替代真机验证。

---

## 已实现能力

### 1. 免编译与双轨运行时体系
- **双轨便携运行时**：剥离 MSYS2 / Rust / 源码仓库依赖，本机页按 **macOS（Lemon vGPU）** 与 **Linux / Android（VirtIO-GPU）** 分类管理，支持 GitHub Release（含系统代理）在线下载、断点续传、SHA-256 校验、原子切换与本地 `.tar.zst` 导入。
- **宿主机体检与引导**：免提权检测 WHPX（缺失时支持 UAC 一键开启）、Hyper-V 启动项开关门禁、物理与可用提交内存预检、Vulkan 独立显卡识别、大小核（P/E/LP-E）拓扑与处理器计划检查、数据盘总线类型风险提示。
- **统一发布物与扩展体系**：桌面界面与命令行共用单个 `lemon-unr.exe`，内置多语种架构（`zh-CN` / `en-US` + 语言包插件）、插件安全扫描与市场、内置 MCP / Computer Use 桥接及应用内自更新。

### 2. macOS、Linux 与 Android 装机与虚拟机管理
- **多系统「镜像市场」与工作台**：内置 macOS（Apple 官方完整/恢复包）、Linux（Ubuntu / Debian / Fedora / openSUSE）与 Android（Bliss OS / Bass OS / LineageOS x86 / PrimeOS / Android-x86）官方目录，支持多版本并发下载、可配置分层镜像存储目录、Studio Bento × Liquid Glass 多系统工作台、6 套双模式配色、侧栏拖拽排序与 `Ctrl+K` 命令面板。
- **macOS（Lemon vGPU）**：直连 Apple 目录下载完整离线安装包（支持断点续传、空间预检与离线脚本实时进度）、离线首启预配置（`REIMSPROV`）、QMP 一键键入恢复命令（兼容新版 `reims-ctl` Windows 哈希 QMP 套接字路径）、预设界面语言、Npcap 桥接热切、原始磁盘直通、嵌套虚拟化、时区同步、宿主代理共享与宿主 DNS 代理。
- **Linux（VirtIO-GPU 3D，Phase 1 已落地）**：VirtIO-GPU Venus（Vulkan 1.4）/ VirGL（OpenGL 4.6）/ 安全 2D、UEFI (OVMF) 与 Legacy BIOS、独立磁盘 I/O 线程、对齐 macOS 的 5 步创建向导（ISO / 云镜像 + Cloud-Init / 已有磁盘 / 空白磁盘）与 6 分类设置弹窗。
- **Android（x86-64，Phase 2 已落地，多开长期压力待验证）**：内置 `builtin.driver.qemu-android` 档案，默认 VirGL OpenGL ES 3.2（可选实验性 Venus / 安全 2D，配合多平面 YUV PBO 流式上传与独立磁盘 IOThread / 48 kHz DirectSound）、`virtio-tablet` 触控、横竖屏手机/平板分辨率预设、自动分配并探测回环 ADB 端口、免装伴生 App 的 **Android Guest Tools（ADB）**（一键装 APK、`/sdcard/Download/LemonShare` 双向文件互传、宿主代理同步、时区同步、DPI 与横竖屏切换）、独立彩色窗口图标与 CoW 派生独立 MAC/ADB 端口多开。
- **统一运维与 AI 控制**：运行中配置编辑与待生效变更汇总、自定义多条宿客端口转发（运行中 QMP 热生效 + 冲突检测）、停机扩容与空间回收、CoW 秒级派生、停机恢复点（创建/回滚/删除）、脱敏排障诊断包导出以及内置 47 项跨系统 MCP 工具。

### 3. 日常使用与宿客互通
- **显示与性能**：按屏幕分辨率与缩放自动匹配 HiDPI、无边框全屏与全局全屏热键、按 VM 实时 CPU 亲和性、DWM 实时 3D/4K 缩略图预览与全分辨率截图、窗口置前与离屏救援、各系统独立 Windows 窗口与任务栏图标。
- **三平台 Guest Tools**：macOS（`REIMSTOOLS`）与 Linux（`LEMONTOOLS`，含原生 GNOME Shell Wayland 零弹窗剪贴板扩展与 KDE/wlroots/X11 支持）均提供图文/文件双向剪贴板、窗口拖放直达桌面、共享文件夹、WebDAV、防休眠、宿主代理同步与宿主机 DNS；Android 提供免装 App 的 ADB Guest Tools。
- **常驻与远程连接**：系统托盘常驻与每台 VM 独立子菜单、SSH 22 / ADB 5555 端口连通检测、交互式开通引导与 VS Code Remote-SSH。

---

## 近期重点（P0）

优先打磨和验证已有能力，在 P0 任务稳定前不堆砌新子系统。

### 1. 首次装机与发版闭环
- 在运行时仓库的 [Preview CI](https://github.com/lemon-casino/vgpu/actions/workflows/runtime-preview.yml) 验证公开资产的 `manifest.json`、补丁队列与源码包一致性。
- 在多种受支持的 Windows 10 / 11、GPU 与 macOS 组合上跑通完整开箱流程（干净目录 → 体检 → 安装运行时 → 下载离线包 → 装机 → 退出恢复模式）。
- 完善中断与异常场景的故障恢复（断网续传、磁盘不足、取消 UAC、运行时损坏），确保失败后可安全重试且不残留半配置虚拟机。

### 2. 日常主力体验与上游性能跟进
- 持续跟进上游 [`steelbrain/reims-vgpu`](https://github.com/steelbrain/reims-vgpu) 的 Windows 图形与窗口改进（热切全屏、无黑边窗口缩放、原生 Windows Vulkan 后端、首帧延迟优化、自由指针 `Win → Command` 映射），合入后经 `alpha` 冒烟升级至 `stable`。跟踪明细见[运行时补丁文档](https://github.com/lemon-casino/vgpu/blob/master/packaging/windows-runtime/patches/README.md)。
- 推动当前本地兼容性补丁上游化，并逐步清零 `patches/` 队列。
- 在真实宿主完成长时间开发负载验证（编译、浏览器、多任务、图文剪贴板、WebDAV 挂载、Windows 盘符只读共享、音频/麦克风与休眠唤醒恢复）。
- 修复 WebDAV 共享目录可经 Junction 逃逸的路径校验缺陷，并把共享目录与只读盘统一到基于 `os.Root` 的路径安全层；随后按测量结果推进小文件 I/O 优化。

### 3. 恢复点与磁盘操作可靠性
- 对停机恢复点（创建/回滚/删除）、CoW 派生启动、大容量 VMDK 转换以及停机扩容/空间回收完成真机中断与边界测试，确保空间不足或中途中断不会破坏原盘与 backing file 链。
- 补充数据目录离线备份与迁移说明（明确快照不等于跨盘备份）。

---

## 下一步计划（P1）

### 多平台虚拟机演进（详情见 [`multi-os-vgpu-plan.md`](multi-os-vgpu-plan.md)）
- **Phase 2 深度打磨 — Android（x86-64）**：在真实宿主完成多开并发 ADB 压力测试、剪贴板双向同步（按需轻量桥接）以及 `vulkan.virtio.so` / ARM 转译层兼容性验证。
- **Phase 3 — Windows（x86-64）**：新增 `builtin.driver.qemu-windows` 档案，先提供 OVMF + `virtio-win` 官方签名驱动的稳态沙盒，再按需分层评估 3D / Hyper-V GPU-P 扩展。

---

## 按需评估

以下能力仅在有明确场景和可验证方案后才进入版本排期：

- **扩展与插件体系**：架构草案见 [docs/plugin-architecture.md](plugin-architecture.md)，待核心体验稳定后分阶段评估。
- **Windows USB 设备直通**：依赖 WinUSB / UsbDk 驱动替换，签名与稳定性风险较高，仅在确有 iPhone 真机调试或硬件密钥刚需时做最小原型评估。
- **独立导出/迁移与备份调度**：先验证数据目录离线备份方案是否足够，再评估独立归档格式与恢复校验。

---

## 不做的事

- **不长期维护上游 fork**：对 `reims-vgpu` / QEMU 的改动只走临时补丁队列，上游合入即退役。
- **不向默认用户分发未验证的上游最新提交**：CI 产物先进入 `alpha` 预发布，经真机冒烟并人工确认后才升级为 `stable`。
- **暂不做 TAP / 虚拟网卡驱动安装器**：维护与驱动签名成本高，优先做好用户态网络、端口转发与 Guest Tools。
- **暂不做运行中内存热快照（`savevm`）**：在 `reims-vgpu` 显存与设备状态序列化未获上游验证前，以停机恢复点和 CoW 派生为准。
- **不兼容已淘汰的旧图形栈**：不引入 `apple-gfx` 等旧后端，不为堆砌参数列表而增加复杂界面。
