<p align="center">
  <a href="https://github.com/lemon-casino/UNR">
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset="./.github/readme/banner-dark.svg" />
      <img src="./.github/readme/banner-light.svg" width="440" alt="Lemon-UNR" />
    </picture>
  </a>
</p>

<p align="center">
  <strong>GPU-accelerated macOS, Linux &amp; Android virtual machine workbench for Windows &amp; Linux. Ready out of the box.</strong>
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
  <a href="https://github.com/lemon-casino/UNR/releases"><strong>Download</strong></a> ·
  <a href="#quick-start">Quick Start</a> ·
  <a href="#screenshots">Screenshots</a> ·
  <a href="./CHANGELOG.md">Changelog</a> ·
  <a href="./docs/roadmap.md">Roadmap</a>
</p>

<p align="center">
  <a href="./README.md">简体中文</a> · <strong>English</strong>
</p>

<br />

<p align="center">
  <img src="./.github/readme/hero.webp" width="100%" alt="Lemon-UNR Studio Bento workbench showing the multi-OS VM Fleet and macOS VM detail view" />
</p>

<br />

Lemon-UNR is a zero-compile **Windows & Linux x86-64** multi-OS desktop VM workbench powered by dual-track portable runtimes from [lemon-casino/vgpu](https://github.com/lemon-casino/vgpu) (**macOS · Lemon vGPU** and **Linux / Android · VirtIO-GPU**). Installing runtimes, downloading OS images from the built-in Image Market, provisioning guests, and daily host–guest workflows all happen in one window.

> Active development — see the [Multi-OS & vGPU Plan](./docs/multi-os-vgpu-plan.md) for the Linux / Android / Windows roadmap.

## Highlights

- **Tri-platform GPU acceleration**: macOS Metal graphics run on your Windows GPU via **Lemon vGPU** (Vulkan); Linux and Android x86-64 run with hardware-accelerated **VirtIO-GPU (Venus Vulkan 1.4 / VirGL OpenGL 4.6 & OpenGL ES 3.2)**, dedicated disk IOThread, and planar YUV PBO streaming optimizations.
- **Zero-compile organized runtimes**: download a single `lemon-unr.exe` and run it. The Engine page groups **macOS · Lemon vGPU** and **Linux / Android · VirtIO-GPU** portable runtimes separately, with one-click online install, proxy support, resume, SHA-256 verification, and local `.tar.zst` archive import.
- **Built-in Multi-OS Image Market**: browse and concurrently download official images for **macOS** (Apple full/recovery installers), **Linux** (Ubuntu, Debian, Fedora, openSUSE), and **Android** (Bliss OS, Bass OS, LineageOS x86, PrimeOS, Android-x86) into a configurable layered image directory, with one-click VM creation.
- **Studio Bento × Liquid Glass workbench**: full-width VM Fleet (card/table views with live 3D thumbnails) and Host Overview, 6 dual-mode color palettes (12 light/dark schemes), drag-and-drop sidebar ordering, `Ctrl+K` command palette, plus a unified 5-step creation wizard and 6-category settings modal.

Once your VM is running:

- **Guest Tools across all three platforms**:
  - **macOS (`REIMSTOOLS`) & Linux (`LEMONTOOLS`)**: two-way text, image, and file clipboard (with a zero-popup native GNOME Shell Wayland clipboard extension plus KDE / wlroots / X11 support), drag-and-drop onto the guest Desktop, shared folders & WebDAV, keep-awake, host proxy sync, and host DNS forwarding.
  - **Android (ADB Guest Tools, zero companion APK)**: auto-discovers host `adb` and provides one-click `.apk` installation, bidirectional file transfer (`/sdcard/Download/LemonShare`), one-click host HTTP proxy sync, Windows timezone sync, live DPI scaling, and screen orientation switching (Auto / Portrait / Landscape).
- Type with Windows IMEs and emoji directly; macOS, Linux, and Android VMs each display their own crisp Windows window and taskbar icon.
- Save a restore point before updates and roll back in one click; resize/compact disks, CoW-clone a stopped VM in seconds, tune live hybrid CPU core affinity, and hot-switch Npcap bridged uplinks.
- Close the window and it stays in the tray, with clipboard and sharing still working.
- SSH & ADB port forwarding with live status checks, VS Code Remote-SSH, built-in **Lemon-UNR MCP (54 cross-OS AI control tools)**, and full CLI support from the same executable.

For everything else, see the [changelog](./CHANGELOG.md).

## Screenshots

<table>
  <tr>
    <td width="50%">
      <img src="./.github/readme/fleet.webp" alt="Multi-OS VM Fleet view" />
      <p align="center"><sub>VM Fleet (Multi-OS)</sub></p>
    </td>
    <td width="50%">
      <img src="./.github/readme/market.webp" alt="Multi-OS Image Market" />
      <p align="center"><sub>Image Market (macOS / Linux / Android)</sub></p>
    </td>
  </tr>
  <tr>
    <td width="50%">
      <img src="./.github/readme/vm-macos.webp" alt="macOS VM detail page" />
      <p align="center"><sub>macOS VM Detail (Lemon vGPU)</sub></p>
    </td>
    <td width="50%">
      <img src="./.github/readme/vm-linux.webp" alt="Linux VM detail page" />
      <p align="center"><sub>Linux VM Detail (VirtIO-GPU)</sub></p>
    </td>
  </tr>
  <tr>
    <td width="50%">
      <img src="./.github/readme/wizard.webp" alt="Multi-OS 5-step create wizard" />
      <p align="center"><sub>Multi-OS 5-Step Create Wizard</sub></p>
    </td>
    <td width="50%">
      <img src="./.github/readme/settings.webp" alt="6-category VM settings modal" />
      <p align="center"><sub>6-Category VM Settings</sub></p>
    </td>
  </tr>
</table>

## Quick Start

### Requirements

- **Windows 10 / 11 (x86-64)** (WHPX) or **Linux (x86-64, glibc ≥ 2.35, e.g. Ubuntu 22.04+, Debian 12+, Fedora 39+, Arch)** (`/dev/kvm`), with Intel VT-x or AMD-V enabled in BIOS
- A Vulkan 1.3+ GPU, NVIDIA RTX or AMD Radeon (Linux Mesa RADV) series recommended
- 16 GB of RAM or more
- 150 GB of free disk space, 60 GB at minimum, ideally on an NVMe SSD

### Install and set up

Download the build for your OS from [Releases](https://github.com/lemon-casino/UNR/releases):
- **Windows**: download `lemon-unr-*-windows-amd64.exe` and double-click it;
- **Linux**: download `lemon-unr-*-linux-amd64.AppImage` (`chmod +x` and run; supports in-app self-update) or install the `.deb` package (`sudo apt install ./lemon-unr_*_amd64.deb`), and ensure your user is in the `kvm` group (`sudo usermod -aG kvm $USER`).

1. **First launch**: pick a data folder, check your PC, and install the **macOS · Lemon vGPU** or **Linux / Android · VirtIO-GPU** runtime from the Engine page. If virtualization is off, turn it on in one click and restart Windows.
2. **Download an OS image**: open **Image Market** in the sidebar to download a macOS offline installer, Linux ISO/cloud image, or Android x86-64 image, then click **New VM** directly.
3. **Install the guest**:
   - **macOS**: start the VM and click the guide's one-click type button in Recovery Terminal (live copy progress is shown automatically). When Setup Assistant appears, click **Exit recovery mode**.
   - **Linux / Android**: pick `Linux (VirtIO-GPU)` or `Android (x86-64)` in the 5-step wizard, attach your downloaded image, and follow the guest installer.
4. **Enable Guest Tools**: for macOS and Linux, click **Install…** on the VM page and run the shown command in the guest terminal; for Android, no companion app is needed — once booted and connected over ADB, APK install, file transfer, host proxy sync, timezone sync, DPI, and orientation work directly from the VM page.

<details>
<summary>Command line</summary>

Run `lemon-unr.exe` with no arguments to open the desktop window, or with a subcommand to run it in the terminal:

```powershell
lemon-unr doctor | Out-Host                                           # Check your PC
lemon-unr runtime fetch | Out-Host                                    # Install macOS (Lemon vGPU) runtime
lemon-unr runtime fetch --kind qemu-virtio --alpha | Out-Host         # Install Linux / Android (VirtIO-GPU) runtime
lemon-unr installer download tahoe | Out-Host                         # Download macOS offline installer (resumable)
lemon-unr vm create macos-tahoe | Out-Host                            # Create a macOS VM
lemon-unr vm create --driver builtin.driver.qemu-linux linux-dev `
  --opt iso_path=debian.iso | Out-Host                                # Create a Linux VM
lemon-unr vm create --driver builtin.driver.qemu-android android-vm `
  --opt iso_path=bliss.iso | Out-Host                                 # Create an Android VM
lemon-unr vm start macos-tahoe | Out-Host                             # Start the VM
lemon-unr vm stop macos-tahoe | Out-Host                              # Shut down the VM
```

In PowerShell or cmd, add `| Out-Host` so the terminal waits for the command to finish. `lemon-unr help` lists every subcommand.

</details>

<details>
<summary>Build from source</summary>

Requires [Go](https://go.dev/dl/), [Node.js](https://nodejs.org), [pnpm](https://pnpm.io) and [Wails](https://wails.io/docs/gettingstarted/installation):

```powershell
git clone https://github.com/lemon-casino/UNR
cd UNR
wails build
```

The binary is written to `build\bin\lemon-unr.exe`.

</details>

## License & Notice

- Lemon-UNR is licensed under [Apache-2.0](./LICENSE). Runtime components such as QEMU ship as separate programs; their licenses are in [`NOTICE.md`](./NOTICE.md), and every runtime release includes the matching source.
- Lemon-UNR contains no Apple system files; installers are downloaded from Apple on your machine. **The macOS license only permits virtualization on Apple hardware**, so assess your own compliance on other hardware. This project is not affiliated with Apple Inc.; macOS is a registered trademark of Apple Inc.

## Links

- [LINUX DO](https://linux.do/) — Community forum

<br />

## Star History

<a href="https://www.star-history.com/#lemon-casino/UNR&Date">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/svg?repos=lemon-casino/UNR&type=Date&theme=dark" />
    <source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/svg?repos=lemon-casino/UNR&type=Date" />
    <img alt="Star History Chart" src="https://api.star-history.com/svg?repos=lemon-casino/UNR&type=Date" />
  </picture>
</a>
