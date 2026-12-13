<p align="center">
  <a href="https://github.com/lemon-casino/UNR">
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset="./.github/readme/banner-dark.svg" />
      <img src="./.github/readme/banner-light.svg" width="440" alt="Lemon-UNR" />
    </picture>
  </a>
</p>
<p align="center">
  <strong>为 Windows 与 Linux 打造的 macOS、Linux 与 Android 图形加速虚拟机工作台。开箱即用、免编译。</strong>
</p>

<p align="center">
  <img src="https://img.shields.io/badge/macOS-Tahoe%2026-16182e?logo=apple&logoColor=white" alt="macOS Tahoe 26" />
  <img src="https://img.shields.io/badge/Linux-VirtIO--GPU%203D-2b8a6e?logo=linux&logoColor=white" alt="Linux VirtIO-GPU 3D" />
  <img src="https://img.shields.io/badge/Android-x86--64%20%7C%20ADB-3ddc84?logo=android&logoColor=16182e" alt="Android x86-64" />
  <img src="https://img.shields.io/badge/host-Windows%2010%2F11%20%7C%20Linux%20x64-0078D4" alt="Windows 10/11 | Linux x64" />
  <a href="https://github.com/lemon-casino/UNR/releases"><img src="https://img.shields.io/github/v/release/lemon-casino/UNR?label=release&color=3b8cff" alt="release" /></a>
  <a href="https://github.com/lemon-casino/UNR/stargazers"><img src="https://img.shields.io/github/stars/lemon-casino/UNR?style=flat&label=stars&logo=github&color=ffb86b" alt="GitHub stars" /></a>
  <a href="./LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-ff7a9a" alt="license Apache-2.0" /></a>
</p>

<p align="center">
  <a href="https://github.com/lemon-casino/UNR/releases"><strong>下载</strong></a> ·
  <a href="#快速开始">快速开始</a> ·
  <a href="#界面">界面</a> ·
  <a href="./CHANGELOG.md">更新日志</a> ·
  <a href="./docs/roadmap.md">路线图</a>
</p>

<p align="center">
  <strong>简体中文</strong> · <a href="./README.en.md">English</a>
</p>

<br />

<p align="center">
  <img src="./.github/readme/hero.webp" width="100%" alt="Lemon-UNR Studio Bento 工作台：虚机管理多系统舰队视图与 macOS 虚拟机详情页" />
</p>

<br />

Lemon-UNR 是面向 **Windows 与 Linux x86-64** 的免编译多系统桌面虚拟机工作台，基于 [lemon-casino/vgpu](https://github.com/lemon-casino/vgpu) 双轨便携运行时（**macOS · Lemon vGPU** 与 **Linux / Android · VirtIO-GPU**）。安装内核、逛镜像市场下载系统镜像、创建配置虚拟机与日常宿客互通，全部在一个窗口内完成。

> 仍在持续迭代，多平台演进方案见 [多平台虚拟机与 vGPU 路线文档](./docs/multi-os-vgpu-plan.md)。

## 特点

- **三平台显卡加速**：macOS 的 Metal 图形经 **Lemon vGPU**（Vulkan）交给 Windows 独显执行；Linux 与 Android x86-64 经 **VirtIO-GPU（Venus Vulkan 1.4 / VirGL OpenGL 4.6 & OpenGL ES 3.2）** 硬件加速，配合独立磁盘 I/O 线程与多平面 YUV PBO 流式渲染优化。
- **免编译与分类内核管理**：下载单个 `lemon-unr.exe` 即用。「硬件内核」按 **macOS · Lemon vGPU** 与 **Linux / Android · VirtIO-GPU** 分类管理便携运行时，支持应用内一键下载、系统代理、断点续传、SHA-256 校验与本地 `.tar.zst` 导入。
- **内置多系统「镜像市场」**：直连官方源获取 **macOS**（Apple 完整/恢复安装包）、**Linux**（Ubuntu / Debian / Fedora / openSUSE）与 **Android**（Bliss OS / Bass OS / LineageOS x86 / PrimeOS / Android-x86）镜像，支持多版本真正并发下载、可配置分层镜像存储目录与一键新建虚拟机。
- **Studio Bento × Liquid Glass 工作台**：宽屏「虚机管理」舰队页（卡片/表格视图与实时 3D 缩略图）与「主机总览」、6 套双模式配色（12 种亮/暗视觉方案）、侧栏工作区拖拽排序、`Ctrl+K` 全局命令面板，以及对齐的 5 步创建向导与 6 分类设置弹窗。

装好之后：

- **三平台 Guest Tools**：
  - **macOS（`REIMSTOOLS`）与 Linux（`LEMONTOOLS`）**：图文与文件双向剪贴板（Linux 内置原生 GNOME Shell Wayland 零弹窗剪贴板扩展，并兼容 KDE / wlroots / X11）、窗口拖放直传桌面、共享目录与 WebDAV、防休眠、宿主代理同步与宿主机 DNS 转发。
  - **Android（ADB Guest Tools，免装伴生 App）**：自动发现本机 `adb`，提供一键安装 `.apk`、宿客双向文件互传（`/sdcard/Download/LemonShare`）、宿主机代理一键同步、时区同步、实时 DPI 缩放与横竖屏方向切换。
- 中文输入法和 emoji 可直接输入；macOS / Linux / Android 虚拟机各自显示清晰的独立 Windows 窗口与任务栏图标。
- 升级系统前留个恢复点，出问题一键回滚；支持停机扩容、空间回收、关机秒级 CoW 派生副本、实时大小核亲和绑核与 Npcap 物理网卡桥接热切。
- 关掉窗口后常驻系统托盘，剪贴板和共享照常工作。
- 支持 SSH / ADB 端口转发与连通检测、VS Code Remote-SSH、内置 **Lemon-UNR MCP（54 项跨系统 AI 控制工具）**，常用操作也可通过同一可执行文件的命令行完成。

更多功能见[更新日志](./CHANGELOG.md)。

## 界面

<table>
  <tr>
    <td width="50%">
      <img src="./.github/readme/fleet.webp" alt="虚机管理多系统舰队页" />
      <p align="center"><sub>虚机管理（多系统舰队视图）</sub></p>
    </td>
    <td width="50%">
      <img src="./.github/readme/market.webp" alt="多系统镜像市场" />
      <p align="center"><sub>镜像市场（macOS / Linux / Android）</sub></p>
    </td>
  </tr>
  <tr>
    <td width="50%">
      <img src="./.github/readme/vm-macos.webp" alt="macOS 虚拟机详情页" />
      <p align="center"><sub>macOS 虚拟机详情（Lemon vGPU）</sub></p>
    </td>
    <td width="50%">
      <img src="./.github/readme/vm-linux.webp" alt="Linux 虚拟机详情页" />
      <p align="center"><sub>Linux 虚拟机详情（VirtIO-GPU）</sub></p>
    </td>
  </tr>
  <tr>
    <td width="50%">
      <img src="./.github/readme/wizard.webp" alt="多系统新建虚拟机向导" />
      <p align="center"><sub>多系统 5 步新建向导</sub></p>
    </td>
    <td width="50%">
      <img src="./.github/readme/settings.webp" alt="6 分类虚拟机设置弹窗" />
      <p align="center"><sub>6 分类虚拟机设置</sub></p>
    </td>
  </tr>
</table>

## 快速开始

### 环境要求

- **Windows 10 / 11（x86-64）**（开启 WHPX）或 **Linux（x86-64，glibc ≥ 2.35，如 Ubuntu 22.04+ / Debian 12+ / Fedora 39+ / Arch）**（开启 `/dev/kvm`），BIOS 里已开启 Intel VT-x 或 AMD-V
- 支持 Vulkan 1.3+ 的显卡，推荐 NVIDIA RTX 或 AMD Radeon（Linux Mesa RADV）系列
- 内存 16 GB 以上
- 磁盘空间 150 GB 以上，最少 60 GB，建议放在高速 NVMe SSD

### 安装与上手

从 [Releases](https://github.com/lemon-casino/UNR/releases) 下载对应系统的安装包运行：
- **Windows**：下载 `lemon-unr-*-windows-amd64.exe`，双击即用；
- **Linux**：下载 `lemon-unr-*-linux-amd64.AppImage`（`chmod +x` 后直接运行，支持应用内自更新）或安装 `.deb` 包（`sudo apt install ./lemon-unr_*_amd64.deb`），并确保当前用户在 `kvm` 组（`sudo usermod -aG kvm $USER`）。

1. **初始化**：按引导选数据目录、体检电脑并在「硬件内核」一键安装 **macOS · Lemon vGPU** 或 **Linux / Android · VirtIO-GPU** 运行时。虚拟化未开时可一键启用并重启 Windows。
2. **下载系统镜像**：打开侧边栏「镜像市场」，下载 macOS 离线安装包、Linux 发行版 ISO/云镜像或 Android x86-64 镜像，完成后可直接点「新建虚拟机」。
3. **安装系统**：
   - **macOS**：启动后在恢复终端里点向导「一键输入命令」即可自动分区并安装（离线脚本实时显示复制进度），看到「设置助理」后点「退出恢复模式」。
   - **Linux / Android**：在 5 步向导中选择对应驱动（`Linux (VirtIO-GPU)` / `Android (x86-64)`）和镜像，启动后按系统安装引导完成安装。
4. **启用 Guest Tools**：macOS / Linux 在虚拟机页点「安装…」运行终端命令即可开通剪贴板、拖放与共享目录；Android 无需安装伴生 App，启动并通过 ADB 连接后即可直接在虚拟机页使用 APK 安装、文件互传、宿主代理、时区、DPI 与方向调节。

<details>
<summary>命令行</summary>

不带参数运行 `lemon-unr.exe` 会打开桌面窗口，带上子命令则在终端里执行：

```powershell
lemon-unr doctor | Out-Host                                           # 检查电脑环境
lemon-unr runtime fetch | Out-Host                                    # 安装 macOS (Lemon vGPU) 运行时
lemon-unr runtime fetch --kind qemu-virtio --alpha | Out-Host         # 安装 Linux / Android (VirtIO-GPU) 运行时
lemon-unr installer download tahoe | Out-Host                         # 下载 macOS 离线安装包（支持续传）
lemon-unr vm create macos-tahoe | Out-Host                            # 新建 macOS 虚拟机
lemon-unr vm create --driver builtin.driver.qemu-linux linux-dev `
  --opt iso_path=debian.iso | Out-Host                                # 新建 Linux 虚拟机
lemon-unr vm create --driver builtin.driver.qemu-android android-vm `
  --opt iso_path=bliss.iso | Out-Host                                 # 新建 Android 虚拟机
lemon-unr vm start macos-tahoe | Out-Host                             # 启动虚拟机
lemon-unr vm stop macos-tahoe | Out-Host                              # 关闭虚拟机
```

在 PowerShell 或 cmd 里要加上 `| Out-Host`，终端才会等命令执行完再返回。`lemon-unr help` 列出全部子命令。

</details>

<details>
<summary>从源码构建</summary>

需要 [Go](https://go.dev/dl/)、[Node.js](https://nodejs.org)、[pnpm](https://pnpm.io) 和 [Wails](https://wails.io/docs/gettingstarted/installation)：

```powershell
git clone https://github.com/lemon-casino/UNR
cd UNR
wails build
```

产物在 `build\bin\lemon-unr.exe`。

</details>

## 许可与声明

- Lemon-UNR 采用 [Apache-2.0](./LICENSE) 协议。运行时里的 QEMU 等组件作为独立程序随附，许可证见 [`NOTICE.md`](./NOTICE.md)，每个运行时 Release 都附带对应源码。
- Lemon-UNR 不包含、不分发任何 Apple 系统文件，安装包由本机直接从 Apple 下载。**macOS 软件许可协议只允许在 Apple 硬件上虚拟化**，在其他硬件上使用请自行评估。本项目与 Apple Inc. 无关，macOS 是 Apple Inc. 的注册商标。

<br />
