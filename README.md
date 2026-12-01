<p align="center">
  <a href="https://github.com/lemon-casino/UNR">
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset="./.github/readme/banner-dark.svg" />
      <img src="./.github/readme/banner-light.svg" width="440" alt="Lemon-UNR" />
    </picture>
  </a>
</p>
<p align="center">
  <strong>为 Windows 打造的 macOS 虚拟机。图形加速、开箱即用。</strong>
</p>


<p align="center">
  <img src="https://img.shields.io/badge/macOS-Tahoe%2026-16182e?logo=apple&logoColor=white" alt="macOS Tahoe 26" />
  <img src="https://img.shields.io/badge/host-Windows%2010%20%7C%2011-0078D4?logo=data:image/svg%2bxml;base64,PHN2ZyB4bWxucz0iaHR0cDovL3d3dy53My5vcmcvMjAwMC9zdmciIHZpZXdCb3g9IjAgMCAyNCAyNCI+PHBhdGggZmlsbD0id2hpdGUiIGQ9Ik0wIDMuNCA5LjggMnY5LjRIMHptMTEtMS42TDI0IDB2MTEuM0gxMXpNMCAxMi42aDkuOFYyMkwwIDIwLjZ6bTExIDBoMTNWMjRsLTEzLTEuOHoiLz48L3N2Zz4=" alt="Windows 10 | 11" />
  <a href="https://github.com/lemon-casino/UNR/releases"><img src="https://img.shields.io/github/v/release/lemon-casino/UNR?label=release&color=3b8cff" alt="release" /></a>
  <a href="https://github.com/lemon-casino/UNR/stargazers"><img src="https://img.shields.io/github/stars/lemon-casino/UNR?style=flat&label=stars&logo=github&color=ffb86b" alt="GitHub stars" /></a>
  <a href="./LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-ff7a9a" alt="license Apache-2.0" /></a>
</p>

<p align="center">
  <a href="https://github.com/lemon-casino/UNR/releases"><strong>下载</strong></a> ·
  <a href="#快速开始">快速开始</a> ·
  <a href="#界面">界面</a> ·
  <a href="./docs/roadmap.md">路线图</a>
</p>

<p align="center">
  <strong>简体中文</strong> · <a href="./README.en.md">English</a>
</p>

<br />

<p align="center">
  <img src="./.github/readme/hero.webp" width="100%" alt="Lemon-UNR 主窗口：浅色外观下的虚拟机页与深色外观下的内核页" />
</p>

<br />

Lemon-UNR 是 [reims-vgpu](https://github.com/steelbrain/reims-vgpu) 的 Windows 桌面应用。装运行时、下载 macOS、建虚拟机和日常使用，都在一个窗口里完成。

> 仍在早期迭代，功能和界面会继续调整。

## 特点

- **显卡加速**：macOS 的 Metal 图形经 Vulkan 交给 Windows 独显执行。
- **免编译**：下载一个 exe 就能用。运行时在应用里一键安装，支持系统代理和本地压缩包导入。
- **装机不用敲命令**：安装包直接从 Apple 下载；在恢复模式里点一下，装机命令会自动键入，抹盘和安装随即开始。

装好之后：

- 剪贴板（含图片）和共享文件夹与 Windows 互通，文件拖进窗口就能传进 macOS
- 中文输入法和 emoji 可以直接输入
- 升级系统前留个恢复点，出问题一键回滚；关机的虚拟机能秒级派生副本
- 关掉窗口后常驻托盘，剪贴板和共享照常工作
- 支持 SSH 端口转发和 VS Code 远程连接，常用操作也能在命令行里完成

更多功能见[更新日志](./CHANGELOG.md)。

## 界面

<table>
  <tr>
    <td width="50%">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="./.github/readme/host-dark.webp" />
        <img src="./.github/readme/host-light.webp" alt="内核页" />
      </picture>
      <p align="center"><sub>内核</sub></p>
    </td>
    <td width="50%">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="./.github/readme/vm-dark.webp" />
        <img src="./.github/readme/vm-light.webp" alt="虚拟机页" />
      </picture>
      <p align="center"><sub>虚拟机</sub></p>
    </td>
  </tr>
  <tr>
    <td width="50%">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="./.github/readme/settings-dark.webp" />
        <img src="./.github/readme/settings-light.webp" alt="虚拟机设置" />
      </picture>
      <p align="center"><sub>虚拟机设置</sub></p>
    </td>
    <td width="50%">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="./.github/readme/wizard-dark.webp" />
        <img src="./.github/readme/wizard-light.webp" alt="新建虚拟机向导" />
      </picture>
      <p align="center"><sub>新建虚拟机</sub></p>
    </td>
  </tr>
</table>

## 快速开始

### 环境要求

- Windows 10 / 11（64 位），BIOS 里已开启 Intel VT-x 或 AMD-V
- 支持 Vulkan 的独立显卡，推荐 NVIDIA RTX 系列
- 内存 16 GB 以上
- 磁盘空间 150 GB 以上，最少 60 GB，最好不放在系统盘

### 安装与上手

从 [Releases](https://github.com/lemon-casino/UNR/releases) 下载 `lemon-unr.exe`，双击运行。

1. **初始化**：按引导选数据目录、检查电脑、安装运行时。虚拟化没开的话可以一键开启，之后重启 Windows。
2. **新建虚拟机**：点侧边栏的 **+**，安装来源选「离线安装包」，设好 CPU、内存和磁盘。
3. **安装 macOS**：启动虚拟机，在恢复终端里点键盘图标，装机命令自动键入。看到「设置助理」后点「退出恢复模式」。
4. **安装 Guest Tools**：进入桌面后，在虚拟机页 Guest Tools 一行点「安装…」，再到 macOS 终端运行页面给出的命令。装好后剪贴板、共享文件夹和中文输入就能用了。

<details>
<summary>命令行</summary>

不带参数运行 `lemon-unr.exe` 会打开窗口，带上子命令则在终端里执行：

```powershell
lemon-unr doctor | Out-Host                    # 检查电脑环境
lemon-unr runtime fetch | Out-Host             # 安装运行时
lemon-unr installer download tahoe | Out-Host  # 下载安装包（支持续传）
lemon-unr vm create macos-tahoe | Out-Host     # 新建虚拟机
lemon-unr vm start macos-tahoe | Out-Host      # 启动虚拟机
lemon-unr vm stop macos-tahoe | Out-Host       # 关闭虚拟机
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
