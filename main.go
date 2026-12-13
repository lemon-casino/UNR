package main

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"os"
	"runtime"
	"time"

	"github.com/lemon-casino/UNR/internal/app"
	"github.com/lemon-casino/UNR/internal/cli"
	"github.com/lemon-casino/UNR/internal/host"
	"github.com/lemon-casino/UNR/internal/selfupdate"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/linux"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
)

//go:embed all:frontend/dist
var assets embed.FS

//go:embed assets/logo.png
var trayIconPNG []byte

//go:embed LICENSE
var licenseText string

//go:embed NOTICE.md
var noticeText string

func main() {
	args := os.Args[1:]
	if len(args) == 3 && args[0] == host.QEMUASLRHelperArg {
		if err := host.ApplyQEMUASLR(args[1], args[2]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			if errors.Is(err, host.ErrQEMUASLRImagePolicy) {
				os.Exit(host.QEMUASLRImagePolicyExitCode)
			}
			os.Exit(1)
		}
		return
	}
	if cli.IsCommand(args) {
		attachConsole()
		os.Exit(cli.Main(args))
	}
	launch, _ := cli.ParseWindowArgs(args)
	if launch.CloseVM != "" {
		if !cli.ForwardVMClose(launch.CloseVM) {
			os.Exit(1)
		}
		return
	}
	if launch.WaitPID != 0 {
		// Relaunched by an in-app update: let the old window exit first, or the
		// single-instance lock below hands this launch back to it.
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		_ = host.WaitProcessExit(ctx, launch.WaitPID, "")
		cancel()
	}

	releaseStartup := func() {}
	if !launch.TakeoverRelaunch {
		if release, err := selfupdate.LockDesktopStartup(cli.InstanceID); err == nil {
			releaseStartup = release
			defer release()
			if !launch.Background && launch.WaitPID == 0 && launch.StartVM == "" {
				pid := cli.WindowForUpdate()
				relaunch := launch
				relaunch.TakeoverRelaunch = true
				restarted, err := selfupdate.Takeover(pid, relaunch.Args(), cli.DesktopWindowPID)
				if restarted {
					return
				}
				if err != nil {
					selfupdate.ReportTakeoverError(err)
					return
				}
			}
		}
	}

	if runtime.GOOS == "linux" && os.Getenv("WEBKIT_DISABLE_DMABUF_RENDERER") == "" {
		// Prevent NVIDIA Wayland DMA-BUF white-screen / EGL failures in WebKit2GTK
		// and avoid GPU contention with reims-vgpu / Venus VMs.
		_ = os.Setenv("WEBKIT_DISABLE_DMABUF_RENDERER", "1")
	}

	app.RegisterLicenseTexts(licenseText, noticeText)
	desktopApp, hooks := app.New(trayIconPNG, launch)
	onStartup := func(ctx context.Context) {
		releaseStartup()
		hooks.OnStartup(ctx)
	}
	err := wails.Run(&options.App{
		Title:       "Lemon-UNR",
		StartHidden: launch.Background,
		// One window per user. A second launch — double-click, or `lemon-unr vm
		// start` handing a VM over — goes to the running one instead.
		SingleInstanceLock: &options.SingleInstanceLock{
			UniqueId:               cli.InstanceID,
			OnSecondInstanceLaunch: hooks.OnSecondInstanceLaunch,
		},
		Width:     1120,
		Height:    740,
		MinWidth:  920,
		MinHeight: 600,
		Frameless: true,
		DragAndDrop: &options.DragAndDrop{
			EnableFileDrop:     true,
			DisableWebViewDrop: true,
			CSSDropProperty:    "--wails-drop-target",
			CSSDropValue:       "drop",
		},
		AssetServer: &assetserver.Options{
			Assets:  assets,
			Handler: desktopApp.PluginAssetHandler(),
		},
		BackgroundColour: &options.RGBA{R: 244, G: 247, B: 251, A: 255},
		Windows: &windows.Options{
			Theme:                windows.SystemDefault,
			WebviewIsTransparent: false,
			WindowIsTranslucent:  false,
			// Disable WebView2's GPU process: Lemon-UNR's desktop UI is a lightweight
			// control panel, and software compositing avoids WebView2 GPU process crashes,
			// DXGI surface loss on sleep/resume, and VRAM/TDR contention with reims-vgpu.
			WebviewGpuIsDisabled: true,
			OnSuspend:            hooks.OnSuspend,
			OnResume:             hooks.OnResume,
			CustomTheme: &windows.ThemeSettings{
				DarkModeTitleBar:           windows.RGB(18, 22, 32),
				DarkModeTitleBarInactive:   windows.RGB(15, 19, 28),
				DarkModeTitleText:          windows.RGB(241, 245, 249),
				DarkModeTitleTextInactive:  windows.RGB(148, 163, 184),
				DarkModeBorder:             windows.RGB(52, 60, 76),
				DarkModeBorderInactive:     windows.RGB(38, 44, 58),
				LightModeTitleBar:          windows.RGB(244, 247, 251),
				LightModeTitleBarInactive:  windows.RGB(240, 244, 249),
				LightModeTitleText:         windows.RGB(15, 23, 42),
				LightModeTitleTextInactive: windows.RGB(100, 116, 139),
				LightModeBorder:            windows.RGB(209, 217, 230),
				LightModeBorderInactive:    windows.RGB(224, 230, 238),
			},
		},
		Linux: &linux.Options{
			Icon:                trayIconPNG,
			WindowIsTranslucent: false,
			WebviewGpuPolicy:    linux.WebviewGpuPolicyNever,
			ProgramName:         "lemon-unr",
		},
		OnStartup:     onStartup,
		OnBeforeClose: hooks.OnBeforeClose,
		OnShutdown:    hooks.OnShutdown,
		Bind: []any{
			desktopApp,
		},
	})
	if err != nil {
		println("Error:", err.Error())
	}
}
