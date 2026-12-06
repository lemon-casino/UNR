# Third-Party Notices

`Lemon-UNR` itself (Go backend and desktop frontend) is licensed under the Apache
License, Version 2.0 (see `LICENSE`). That license applies to Lemon-UNR's own code
only and is separate from the portable runtime bundle it invokes as an external
child process. Compatibility patches in the runtime repository are licensed
under terms compatible with their target upstream projects (see [runtime patch
licenses](https://github.com/lemon-casino/reims-vgpu/blob/master/packaging/windows-runtime/patches/LICENSE)).

The Lemon-UNR desktop executable also incorporates open-source Go and frontend
libraries (including Wails, React, Radix UI, Lucide, Inter font, Go `golang.org/x`
packages, `klauspost/compress`, and `ulikunitz/xz`) under permissive licenses
(MIT, BSD, ISC, and SIL OFL 1.1); see `go.mod` and `frontend/package.json` for
the complete dependency list.

The portable runtime bundle (`reims-runtime-win-x64-<commit>.tar.zst`) contains
precompiled binaries built from the following upstream open-source projects.
Each runtime release ships the matching source package, `NOTICE.md`, and
`licenses/` (see `docs/portable-runtime-spec.md` §6):

1. **reims-vgpu / reims-ctl**
   - Upstream: https://github.com/steelbrain/reims-vgpu
   - License: `GPL-2.0-or-later OR LGPL-3.0-or-later`
2. **metal2vulkan / metal2vulkan-runtime**
   - Upstream: https://github.com/steelbrain/metal2vulkan
   - License: `GPL-2.0-or-later OR LGPL-3.0-or-later`
3. **reims-util**
   - Upstream: https://github.com/steelbrain/reims-util
   - License: `GPL-2.0-or-later OR LGPL-3.0-or-later`
4. **QEMU (qemu-reims-vgpu fork)**
   - Upstream: https://github.com/steelbrain/qemu-reims-vgpu
   - License: `GPL-2.0-only` / `GPL-2.0-or-later` (and component licenses in QEMU)
5. **MSYS2 CLANG64 runtime libraries, libva, Mesa vaon12**
   - Upstream: https://github.com/msys2/MINGW-packages
   - License: Respective open-source licenses of each packaged DLL (bundled under `licenses/msys2/` in the runtime archive)

No Apple proprietary files, macOS installers, recovery images, or SMC keys are
included in this repository or in any runtime bundle.

### Unicode CLDR Windows timezone data

The Windows timezone fallback table uses the
[CLDR 48 Windows zone mappings](https://github.com/unicode-org/cldr/blob/release-48/common/supplemental/windowsZones.xml).

UNICODE LICENSE V3

COPYRIGHT AND PERMISSION NOTICE

Copyright © 2004-2025 Unicode, Inc.

NOTICE TO USER: Carefully read the following legal agreement. BY
DOWNLOADING, INSTALLING, COPYING OR OTHERWISE USING DATA FILES, AND/OR
SOFTWARE, YOU UNEQUIVOCALLY ACCEPT, AND AGREE TO BE BOUND BY, ALL OF THE
TERMS AND CONDITIONS OF THIS AGREEMENT. IF YOU DO NOT AGREE, DO NOT
DOWNLOAD, INSTALL, COPY, DISTRIBUTE OR USE THE DATA FILES OR SOFTWARE.

Permission is hereby granted, free of charge, to any person obtaining a
copy of data files and any associated documentation (the "Data Files") or
software and any associated documentation (the "Software") to deal in the
Data Files or Software without restriction, including without limitation
the rights to use, copy, modify, merge, publish, distribute, and/or sell
copies of the Data Files or Software, and to permit persons to whom the
Data Files or Software are furnished to do so, provided that either (a)
this copyright and permission notice appear with all copies of the Data
Files or Software, or (b) this copyright and permission notice appear in
associated Documentation.

THE DATA FILES AND SOFTWARE ARE PROVIDED "AS IS", WITHOUT WARRANTY OF ANY
KIND, EXPRESS OR IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF
MERCHANTABILITY, FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT OF
THIRD PARTY RIGHTS.

IN NO EVENT SHALL THE COPYRIGHT HOLDER OR HOLDERS INCLUDED IN THIS NOTICE
BE LIABLE FOR ANY CLAIM, OR ANY SPECIAL INDIRECT OR CONSEQUENTIAL DAMAGES,
OR ANY DAMAGES WHATSOEVER RESULTING FROM LOSS OF USE, DATA OR PROFITS,
WHETHER IN AN ACTION OF CONTRACT, NEGLIGENCE OR OTHER TORTIOUS ACTION,
ARISING OUT OF OR IN CONNECTION WITH THE USE OR PERFORMANCE OF THE DATA
FILES OR SOFTWARE.

Except as contained in this notice, the name of a copyright holder shall
not be used in advertising or otherwise to promote the sale, use or other
dealings in these Data Files or Software without prior written
authorization of the copyright holder.

SPDX-License-Identifier: Unicode-3.0
