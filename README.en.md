<p align="center">
  <a href="https://github.com/lemon-casino/UNR">
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset="./.github/readme/banner-dark.svg" />
      <img src="./.github/readme/banner-light.svg" width="440" alt="Lemon-UNR" />
    </picture>
  </a>
</p>

<p align="center">
  <strong>GPU-accelerated macOS &amp; Linux virtual machines for Windows. Ready out of the box.</strong>
</p>

<p align="center">
  <img src="https://img.shields.io/badge/macOS-Tahoe%2026-16182e?logo=apple&logoColor=white" alt="macOS Tahoe 26" />
  <img src="https://img.shields.io/badge/Linux-VirtIO--GPU%203D-2b8a6e?logo=linux&logoColor=white" alt="Linux VirtIO-GPU 3D" />
  <img src="https://img.shields.io/badge/host-Windows%2010%20%7C%2011-0078D4?logo=data:image/svg%2bxml;base64,PHN2ZyB4bWxucz0iaHR0cDovL3d3dy53My5vcmcvMjAwMC9zdmciIHZpZXdCb3g9IjAgMCAyNCAyNCI+PHBhdGggZmlsbD0id2hpdGUiIGQ9Ik0wIDMuNCA5LjggMnY5LjRIMHptMTEtMS42TDI0IDB2MTEuM0gxMXpNMCAxMi42aDkuOFYyMkwwIDIwLjZ6bTExIDBoMTNWMjRsLTEzLTEuOHoiLz48L3N2Zz4=" alt="Windows 10 | 11" />
  <a href="https://github.com/lemon-casino/UNR/releases"><img src="https://img.shields.io/github/v/release/lemon-casino/UNR?label=release&color=3b8cff" alt="release" /></a>
  <a href="https://github.com/lemon-casino/UNR/stargazers"><img src="https://img.shields.io/github/stars/lemon-casino/UNR?style=flat&label=stars&logo=github&color=ffb86b" alt="GitHub stars" /></a>
  <a href="./LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-ff7a9a" alt="license Apache-2.0" /></a>
</p>

<p align="center">
  <a href="https://github.com/lemon-casino/UNR/releases"><strong>Download</strong></a> ·
  <a href="#quick-start">Quick Start</a> ·
  <a href="#screenshots">Screenshots</a> ·
  <a href="./docs/roadmap.md">Roadmap</a>
</p>

<p align="center">
  <a href="./README.md">简体中文</a> · <strong>English</strong>
</p>

<br />

<p align="center">
  <img src="./.github/readme/hero.webp" width="100%" alt="Lemon-UNR main window showing the VM page in light mode and the Engine page in dark mode" />
</p>

<br />

Lemon-UNR is a zero-compile Windows desktop VM workbench powered by dual-track portable runtimes from [lemon-casino/vgpu](https://github.com/lemon-casino/vgpu) (**macOS · Lemon vGPU** and **Linux / Multi-OS · VirtIO-GPU**). Installing runtimes, provisioning guests, and using them day to day all happen in one window.

> Active development — see the [Multi-OS & vGPU Plan](./docs/multi-os-vgpu-plan.md) for the Linux / Android / Windows roadmap.

## Highlights

- **Dual-platform GPU acceleration**: macOS Metal graphics run on your Windows GPU via **Lemon vGPU** (Vulkan); Linux desktops run with hardware-accelerated **VirtIO-GPU (Venus Vulkan 1.4 / VirGL OpenGL 4.6)**.
- **Nothing to compile & organized runtimes**: download one exe and run it. The Engine page groups **macOS (Lemon vGPU)** and **Linux / Multi-OS (VirtIO-GPU)** runtimes separately, with one-click online install, proxy support, and local archive import.
- **Unified setup & management**: macOS supports direct Apple offline installers and first-boot provisioning; Linux supports installer ISOs, cloud images (with Cloud-Init auto-provisioning), existing disks, and blank disks in a matching 5-step wizard, 6-category settings modal, and live 3D preview thumbnails.

Once your VM is running:

- **Guest Tools for both macOS (`REIMSTOOLS`) and Linux (`LEMONTOOLS`)**: two-way text, image, and file clipboard (with a zero-popup native GNOME Shell Wayland clipboard extension plus KDE / wlroots / X11 support), drag-and-drop onto the guest Desktop, shared folders, and WebDAV
- Type with Windows IMEs and emoji directly; each guest OS displays its own crisp Windows window and taskbar icon
- Save a restore point before updates and roll back in one click; resize/compact disks and CoW-clone a stopped VM in seconds
- Close the window and it stays in the tray, with clipboard and sharing still working
- SSH port forwarding, port-22 status checks, and VS Code Remote-SSH; common tasks also work from the command line

For everything else, see the [changelog](./CHANGELOG.md).

## Screenshots

<table>
  <tr>
    <td width="50%">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="./.github/readme/host-dark.webp" />
        <img src="./.github/readme/host-light.webp" alt="Engine page" />
      </picture>
      <p align="center"><sub>Engine</sub></p>
    </td>
    <td width="50%">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="./.github/readme/vm-dark.webp" />
        <img src="./.github/readme/vm-light.webp" alt="Virtual machine page" />
      </picture>
      <p align="center"><sub>Virtual Machine</sub></p>
    </td>
  </tr>
  <tr>
    <td width="50%">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="./.github/readme/settings-dark.webp" />
        <img src="./.github/readme/settings-light.webp" alt="VM settings" />
      </picture>
      <p align="center"><sub>VM Settings</sub></p>
    </td>
    <td width="50%">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="./.github/readme/wizard-dark.webp" />
        <img src="./.github/readme/wizard-light.webp" alt="New virtual machine wizard" />
      </picture>
      <p align="center"><sub>New Virtual Machine</sub></p>
    </td>
  </tr>
</table>

## Quick Start

### Requirements

- Windows 10 / 11 (64-bit) with Intel VT-x or AMD-V enabled in BIOS
- A discrete Vulkan GPU, NVIDIA RTX series recommended
- 16 GB of RAM or more
- 150 GB of free disk space, 60 GB at minimum, ideally not on the system drive

### Install and set up

Download `lemon-unr.exe` from [Releases](https://github.com/lemon-casino/UNR/releases) and double-click it.

1. **First launch**: pick a data folder, check your PC and install the runtime. If virtualization is off, turn it on in one click and restart Windows.
2. **Create a VM**: click **+** in the sidebar, choose **Offline installer**, and set CPU, memory and disk size.
3. **Install macOS**: start the VM, then click the keyboard icon in Recovery Terminal to type the install command. When Setup Assistant appears, click **Exit recovery mode**.
4. **Install Guest Tools**: on the macOS desktop, click **Install…** on the Guest Tools row of the VM page, then run the command it shows in macOS Terminal. Clipboard, shared folders and IME input work after that.

<details>
<summary>Command line</summary>

Run `lemon-unr.exe` with no arguments to open the window, or with a subcommand to run it in the terminal:

```powershell
lemon-unr doctor | Out-Host                                        # Check your PC
lemon-unr runtime fetch | Out-Host                                 # Install macOS (Lemon vGPU) runtime
lemon-unr runtime fetch --kind qemu-virtio --alpha | Out-Host      # Install Linux (VirtIO-GPU) runtime
lemon-unr installer download tahoe | Out-Host                      # Download macOS offline installer (resumable)
lemon-unr vm create macos-tahoe | Out-Host                         # Create a macOS VM
lemon-unr vm create --driver builtin.driver.qemu-linux linux-dev `
  --opt iso_path=fedora.iso | Out-Host                             # Create a Linux VM
lemon-unr vm start macos-tahoe | Out-Host                          # Start the VM
lemon-unr vm stop macos-tahoe | Out-Host                           # Shut down the VM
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
