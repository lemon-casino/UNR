package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/lemon-casino/UNR/internal/config"
	"github.com/lemon-casino/UNR/internal/datamigrate"
	"github.com/lemon-casino/UNR/internal/driver"
	"github.com/lemon-casino/UNR/internal/driver/reims"
	"github.com/lemon-casino/UNR/internal/host"
	"github.com/lemon-casino/UNR/internal/i18n"
	"github.com/lemon-casino/UNR/internal/installer"
	"github.com/lemon-casino/UNR/internal/opencore"
	"github.com/lemon-casino/UNR/internal/plugin"
	"github.com/lemon-casino/UNR/internal/qmp"
	rt "github.com/lemon-casino/UNR/internal/runtime"
	"github.com/lemon-casino/UNR/internal/version"
	"github.com/lemon-casino/UNR/internal/vmstart"
)

// Package cli is Lemon-UNR's command-line mode. The single lemon-unr.exe opens
// the desktop window when started without a command and runs this package
// when given one (see main.go); both share the internal/ packages.

// Main runs one command and returns the process exit code.
func Main(args []string) int {
	i18n.SetDetailRedactor(reims.RedactText)
	loc, err := run(args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %s\n", i18n.FormatCLIError(loc, err))
		return 1
	}
	return 0
}

// IsCommand reports whether args ask for command-line mode rather than the
// desktop window: anything except no arguments or the window's own flags.
func IsCommand(args []string) bool {
	_, isWindow := ParseWindowArgs(args)
	return !isWindow
}

func run(args []string) (i18n.Locale, error) {
	fs := flag.NewFlagSet("lemon-unr", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	langFlag := fs.String("lang", "", "UI/CLI language: auto | zh-CN | en-US | <BCP-47> | en-XA")
	dataRootFlag := fs.String("data-root", "", "Override lemon-unr data root directory")
	helpFlag := fs.Bool("help", false, "Show CLI usage")
	hFlag := fs.Bool("h", false, "Show CLI usage")
	if err := fs.Parse(args); err != nil {
		return i18n.Detect(), err
	}

	cfgPath := ""
	if *dataRootFlag != "" {
		cfgPath = filepath.Join(*dataRootFlag, config.ConfigFileName)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return i18n.Detect(), err
	}
	if *dataRootFlag != "" {
		cfg.DataRoot = *dataRootFlag
	}
	// Same data-folder upgrade the GUI runs on startup.
	if _, err := datamigrate.Run(cfg.DataRoot, version.Version); err != nil {
		fmt.Fprintln(os.Stderr, "warning:", err)
	}
	// Load enabled static language packs from <DataRoot>/plugins before resolving
	// effective locale so "auto" and custom --lang tags (e.g. ja-JP, zh-TW) work in CLI.
	plugin.LoadStaticLocalePacks(cfg.DataRoot)

	if *langFlag != "" {
		cfg.Locale = i18n.ParsePreference(*langFlag)
	}
	loc := i18n.EffectiveLocale(cfg.Locale)
	cfg.Locale = loc

	rest := fs.Args()
	if len(rest) == 0 || *helpFlag || *hFlag {
		printUsage(loc)
		return loc, nil
	}

	switch rest[0] {
	case "doctor":
		return loc, cmdDoctor(cfg, loc, rest[1:])
	case "runtime":
		return loc, cmdRuntime(cfg, loc, rest[1:])
	case "vm":
		return loc, cmdVM(cfg, loc, rest[1:], *dataRootFlag == "")
	case "installer":
		return loc, cmdInstaller(cfg, loc, rest[1:])
	case "plugin":
		return loc, cmdPlugin(cfg, loc, rest[1:])
	case "host":
		return loc, cmdHost(cfg, rest[1:])
	case "mcp":
		return loc, cmdMCP(rest[1:])
	case "version", "-v", "--version":
		fmt.Printf("lemon-unr %s\n", version.Version)
		return loc, nil
	case "help", "-h", "--help":
		printUsage(loc)
		return loc, nil
	default:
		return loc, fmt.Errorf("unknown command %q", rest[0])
	}
}

func printUsage(loc i18n.Locale) {
	fmt.Println(i18n.T(loc, "cli.usage.header"))
	fmt.Println("\n" + i18n.T(loc, "cli.usage.section_usage"))
	fmt.Println(i18n.T(loc, "cli.usage.line_gui"))
	fmt.Println(i18n.T(loc, "cli.usage.line_cmd"))
	fmt.Println("\n" + i18n.T(loc, "cli.usage.ps_hint"))
	fmt.Println("\n" + i18n.T(loc, "cli.usage.section_commands"))
	for _, k := range []string{
		"cli.usage.cmd_doctor",
		"cli.usage.cmd_rt_avail",
		"cli.usage.cmd_rt_fetch",
		"cli.usage.cmd_rt_install",
		"cli.usage.cmd_rt_list",
		"cli.usage.cmd_rt_use",
		"cli.usage.cmd_rt_remove",
		"cli.usage.cmd_vm_list",
		"cli.usage.cmd_vm_create",
		"cli.usage.cmd_vm_import",
		"cli.usage.cmd_vm_set",
		"cli.usage.cmd_vm_resize",
		"cli.usage.cmd_vm_compact",
		"cli.usage.cmd_vm_start",
		"cli.usage.cmd_vm_stop",
		"cli.usage.cmd_vm_suspend",
		"cli.usage.cmd_vm_resume",
		"cli.usage.cmd_vm_discard_suspend",
		"cli.usage.cmd_vm_type",
		"cli.usage.cmd_inst_list",
		"cli.usage.cmd_inst_dl",
		"cli.usage.cmd_inst_cached",
		"cli.usage.cmd_inst_del",
		"cli.usage.cmd_plugin",
		"cli.usage.cmd_version",
	} {
		fmt.Println(i18n.T(loc, k))
	}
}

func cmdDoctor(cfg *config.Config, loc i18n.Locale, args []string) error {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "Output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	rep := host.Inspect(cfg.DataRoot)
	active, _ := rt.ResolveActive(cfg)

	if *asJSON {
		payload := map[string]any{
			"host":    rep,
			"config":  cfg,
			"runtime": active,
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(payload)
	}

	fmt.Printf("=== %s ===\n", i18n.T(loc, "doctor.title"))
	fmt.Printf("%-36s: %s/%s\n", i18n.T(loc, "doctor.os"), rep.OS, rep.Arch)
	fmt.Printf("%-36s: %dC / %dT\n", i18n.T(loc, "doctor.cpu"), rep.PhysicalCores, rep.LogicalCPUs)
	if rep.HasHybridCores {
		fmt.Printf("%-36s: %s\n", i18n.T(loc, "doctor.pcores"), i18n.T(loc, "doctor.pcores.detail", rep.PCoreCount, rep.PCoreMaskHex, rep.PCoreLogicalCPUs))
		fmt.Printf("%-36s: %s\n", i18n.T(loc, "doctor.ecores"), i18n.T(loc, "doctor.ecores.detail", rep.ECoreCount, rep.ECoreLogicalCPUs))
	}
	if rep.TotalRAMGB > 0 {
		fmt.Printf("%-36s: %s\n", i18n.T(loc, "doctor.ram"), i18n.T(loc, "doctor.ram.detail", rep.TotalRAMGB, rep.AvailRAMGB))
	}
	if rep.FreeDiskGB > 0 {
		fmt.Printf("%-36s: %.1f GB (%s)\n", i18n.T(loc, "doctor.disk"), rep.FreeDiskGB, rep.DataRoot)
	}

	whpxKey := "doctor.whpx.unsupported"
	switch rep.WHPX {
	case host.WHPXReady:
		whpxKey = "doctor.whpx.ok"
	case host.WHPXHypervisorOff:
		whpxKey = "doctor.whpx.hypervisor_off"
	case host.WHPXNoHypervisor:
		whpxKey = "doctor.whpx.no_hv"
	case host.WHPXMissing:
		whpxKey = "doctor.whpx.missing"
	}
	fmt.Printf("%-36s: %s\n", i18n.T(loc, "doctor.whpx"), i18n.T(loc, whpxKey))

	if rep.VulkanProbeError != "" {
		fmt.Printf("%-36s: %s\n", i18n.T(loc, "doctor.gpu"), i18n.M(loc, "doctor.gpu.probe_failed", i18n.Vars{"detail": rep.VulkanProbeError}))
	}
	if len(rep.GPUs) == 0 && rep.VulkanProbeError == "" {
		fmt.Printf("%-36s: %s\n", i18n.T(loc, "doctor.gpu"), i18n.T(loc, "doctor.gpu.none"))
	} else if len(rep.GPUs) > 0 {
		fmt.Printf("%s:\n", i18n.T(loc, "doctor.gpu"))
		for _, g := range rep.GPUs {
			tags := []string{}
			if rep.RecommendedGPU != nil && sameGPU(rep.RecommendedGPU, &g) {
				tags = append(tags, i18n.T(loc, "doctor.gpu.recommended"))
			}
			if g.Compat != "" {
				tags = append(tags, i18n.T(loc, "doctor.gpu.compat."+string(g.Compat)))
			}
			tagStr := ""
			if len(tags) > 0 {
				tagStr = " [" + strings.Join(tags, " | ") + "]"
			}
			meta := []string{}
			if g.VendorID != "" && g.DeviceID != "" {
				meta = append(meta, g.VendorID+":"+g.DeviceID)
			}
			if g.VulkanVersion != "" {
				meta = append(meta, "Vulkan "+g.VulkanVersion)
			}
			if g.DriverVersion != "" {
				meta = append(meta, "drv "+g.DriverVersion)
			}
			metaStr := ""
			if len(meta) > 0 {
				metaStr = " (" + strings.Join(meta, ", ") + ")"
			}
			fmt.Printf("  - [%s] %s%s%s\n", g.Kind, g.Name, metaStr, tagStr)
			if g.VulkanICD != "" {
				fmt.Printf("      ICD: %s\n", g.VulkanICD)
			}
			if note := formatGPUCompatNote(loc, g); note != "" {
				fmt.Printf("      ! %s\n", note)
			}
		}
	}

	if active == nil {
		fmt.Printf("%-36s: %s\n", i18n.T(loc, "doctor.runtime"), i18n.T(loc, "doctor.runtime.none"))
	} else {
		fmt.Printf("%-36s: %s\n", i18n.T(loc, "doctor.runtime"), i18n.T(loc, "doctor.runtime.active", active.Commit, active.Dir))
	}
	if len(rep.DeepBackingChains) > 0 {
		fmt.Printf("%s:\n", i18n.T(loc, "doctor.cow_chain"))
		for _, c := range rep.DeepBackingChains {
			if c.Broken {
				fmt.Printf("  ! %s\n", i18n.T(loc, "doctor.cow_chain.broken", c.VMName, c.Depth, c.Path))
			} else {
				fmt.Printf("  ! %s\n", i18n.T(loc, "doctor.cow_chain.item", c.VMName, c.Depth, host.BackingChainWarnDepth))
			}
		}
	}
	return nil
}

func sameGPU(a, b *host.GPUInfo) bool {
	if a == nil || b == nil {
		return false
	}
	if a.VendorID != "" && a.DeviceID != "" && b.VendorID != "" && b.DeviceID != "" {
		return a.VendorID == b.VendorID && a.DeviceID == b.DeviceID
	}
	return a.VulkanICD != "" && a.VulkanICD == b.VulkanICD && a.Name == b.Name
}

func formatGPUCompatNote(loc i18n.Locale, g host.GPUInfo) string {
	switch g.CompatCode {
	case "amd_legacy_win_driver":
		return i18n.T(loc, "doctor.gpu.warn.amd_legacy", g.CompatDetail)
	case "amd_rdna2_device_lost":
		return i18n.T(loc, "doctor.gpu.warn.amd_rdna2", g.CompatDetail)
	case "vulkan_too_old":
		return i18n.T(loc, "doctor.gpu.err.vulkan_too_old", g.CompatDetail)
	case "vulkan_missing_extensions":
		return i18n.T(loc, "doctor.gpu.err.missing_ext", g.CompatDetail)
	case "vulkan_cpu":
		return i18n.T(loc, "doctor.gpu.err.vulkan_cpu")
	default:
		return ""
	}
}

func activateRuntime(ctx context.Context, cfg *config.Config, loc i18n.Locale, commit string) error {
	return rt.Activate(ctx, cfg, commit, func(warning error) {
		fmt.Fprintln(os.Stderr, i18n.FormatCLIError(loc, warning))
	})
}

func cmdRuntime(cfg *config.Config, loc i18n.Locale, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: lemon-unr runtime <available|fetch|install|list|use|remove>")
	}
	switch args[0] {
	case "install":
		if len(args) < 2 {
			return fmt.Errorf("usage: lemon-unr runtime install <archive.tar.zst|zip>")
		}
		inst, err := rt.InstallFromArchive(cfg, args[1])
		if err != nil {
			if errors.Is(err, rt.ErrRuntimeInUse) {
				return i18n.NewCodedError(loc, "E_RUNTIME_IN_USE", "runtime.install_in_use", nil, err)
			}
			return err
		}
		if err := activateRuntime(context.Background(), cfg, loc, inst.Commit); err != nil {
			return err
		}
		fmt.Println(i18n.T(loc, "runtime.installed", inst.Commit, inst.Dir))
		return nil
	case "list":
		list, err := rt.List(cfg)
		if err != nil {
			return err
		}
		if len(list) == 0 {
			fmt.Println(i18n.T(loc, "runtime.empty"))
			return nil
		}
		for _, item := range list {
			mark := " "
			if item.Active {
				mark = "*"
			}
			kind := item.Kind
			if kind == "" {
				kind = item.Manifest.EffectiveKind()
			}
			apiVer := item.Manifest.EffectiveRuntimeAPI()
			caps := strings.Join(item.Manifest.EffectiveCapabilities(), ",")
			if caps != "" {
				caps = " [" + caps + "]"
			}
			fmt.Printf("%s %-11s %-12s api=%-6s %s%s (%s)\n", mark, kind, item.Commit, apiVer, item.Manifest.QemuVersion, caps, item.Dir)
		}
		return nil
	case "use":
		if len(args) < 2 {
			return fmt.Errorf("usage: lemon-unr runtime use <commit>")
		}
		if err := activateRuntime(context.Background(), cfg, loc, args[1]); err != nil {
			if errors.Is(err, rt.ErrNotFound) {
				return errors.New(i18n.T(loc, "runtime.not_found", args[1]))
			}
			return err
		}
		fmt.Println(i18n.T(loc, "runtime.activated", args[1]))
		return nil
	case "remove", "rm", "delete":
		if len(args) < 2 {
			return fmt.Errorf("usage: lemon-unr runtime remove <commit>")
		}
		inst, err := rt.Remove(cfg, args[1])
		if err != nil {
			switch {
			case errors.Is(err, rt.ErrNotFound):
				return fmt.Errorf("%s", i18n.T(loc, "runtime.not_found", args[1]))
			case errors.Is(err, rt.ErrRemoveActive):
				return fmt.Errorf("%s", i18n.T(loc, "runtime.remove_active", args[1]))
			case errors.Is(err, rt.ErrRuntimeInUse):
				return fmt.Errorf("%s", i18n.T(loc, "runtime.remove_in_use", args[1]))
			default:
				return err
			}
		}
		fmt.Println(i18n.T(loc, "runtime.removed", inst.Commit, inst.Dir))
		return nil
	case "available":
		return cmdRuntimeAvailable(cfg, loc, args[1:])
	case "fetch":
		return cmdRuntimeFetch(cfg, loc, args[1:])
	default:
		return fmt.Errorf("unknown runtime subcommand %q", args[0])
	}
}

func cmdVM(cfg *config.Config, loc i18n.Locale, args []string, viaWindow bool) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: lemon-unr vm <list|create|import|set|start|stop|suspend|resume|discard-suspend|eject|type>")
	}
	prep, err := vmstart.New(*cfg, func(line string) { fmt.Fprintln(os.Stderr, line) })
	if err != nil {
		return err
	}
	client, active := prep.Client, &prep.Runtime
	ctx := context.Background()

	switch args[0] {
	case "list":
		vms, err := client.ListRaw(ctx)
		if err != nil {
			return err
		}
		if len(vms) == 0 {
			fmt.Println(i18n.T(loc, "vm.empty"))
			return nil
		}
		for i := range vms {
			if st, _ := vms[i]["state"].(string); st == "stopped" {
				if dir, _ := vms[i]["dir"].(string); reims.HasSuspendState(dir) {
					vms[i]["state"] = "suspended"
				}
			}
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(vms)
	case "create":
		fs := flag.NewFlagSet("vm create", flag.ContinueOnError)
		driverID := fs.String("driver", driver.BuiltinReimsMacOSDriverID, "Guest VM driver ID (default: builtin.driver.reims-macos)")
		dir := fs.String("dir", "", "Custom VM directory")
		macos := fs.String("macos", "tahoe", "macOS version (e.g. tahoe)")
		cpus := fs.Int("cpus", 8, "vCPU count")
		mem := fs.String("memory", "16G", "RAM size (e.g. 8G, 16G)")
		diskSize := fs.String("disk-size", "128G", "New disk size (e.g. 128G)")
		disk := fs.String("disk", "", "Existing disk image or Windows raw partition path")
		diskMode := fs.String("disk-mode", "", "Existing disk attach mode (copy, in-place)")
		diskCache := fs.String("disk-cache", "", "Disk I/O cache mode (default, writeback, none, unsafe)")
		gpu := fs.String("gpu", "auto", "GPU selector or Vulkan ICD JSON path")
		capture := fs.Bool("capture", false, "Capture keyboard and mouse on window click")
		network := fs.Bool("network", true, "Enable virtual NAT network")
		sshPort := fs.Int("ssh-port", 0, "Forward localhost TCP port to guest SSH (0 for off)")
		logs := fs.Bool("logs", true, "Keep graphics and serial logs")
		guestLang := fs.String("guest-lang", opencore.DefaultGuestLang(loc), "macOS boot/recovery language prev-lang:kbd (e.g. zh-Hans:0, en-US:0)")
		start := fs.Bool("start", false, "Start VM immediately after creation")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() < 1 {
			return fmt.Errorf("usage: lemon-unr vm create [flags] <name>")
		}
		var networkSet bool
		fs.Visit(func(f *flag.Flag) {
			if f.Name == "network" {
				networkSet = true
			}
		})
		name := fs.Arg(0)
		// Route non-reims guest drivers through the plugin Driver Router (§5.3, §10).
		if strings.TrimSpace(*driverID) != "" && *driverID != driver.BuiltinReimsMacOSDriverID {
			mgr, router, err := openCLIPluginManager(cfg, false)
			if err != nil {
				return err
			}
			defer mgr.Close()
			drv, err := router.DriverByID(*driverID)
			if err != nil {
				return err
			}
			if strings.TrimSpace(*disk) != "" || strings.TrimSpace(*diskMode) != "" || strings.TrimSpace(*diskCache) != "" {
				return fmt.Errorf("--disk, --disk-mode, and --disk-cache are only supported by the %s driver", driver.BuiltinReimsMacOSDriverID)
			}
			req := driver.CreateRequest{
				DriverID: drv.ID(),
				Name:     name,
				Dir:      *dir,
				Options: map[string]any{
					"cpus":      *cpus,
					"memory":    *mem,
					"disk_size": *diskSize,
				},
			}
			if issues := drv.ValidateCreate(ctx, req); len(issues) > 0 {
				return fmt.Errorf("%s", issues[0].Message)
			}
			if err := drv.Create(ctx, req, os.Stdout, os.Stderr); err != nil {
				return err
			}
			if *start {
				return drv.Start(ctx, name, os.Stdout, os.Stderr)
			}
			return nil
		}
		if !active.Manifest.HasCapability("win32-native-aio") {
			if dcache := strings.TrimSpace(*diskCache); dcache != "" && !strings.EqualFold(dcache, "default") {
				return errors.New(i18n.T(loc, "validate.disk_cache_requires_runtime"))
			}
			if reims.IsWindowsRawDevicePath(*disk) {
				return errors.New(i18n.T(loc, "validate.raw_disk_requires_runtime"))
			}
		}
		startAfterCreate := *start
		opts := reims.CreateOpts{
			Name:      name,
			Dir:       *dir,
			MacOS:     *macos,
			CPUs:      *cpus,
			Memory:    *mem,
			DiskSize:  *diskSize,
			Disk:      strings.TrimSpace(*disk),
			DiskMode:  strings.TrimSpace(*diskMode),
			DiskCache: strings.TrimSpace(*diskCache),
			GPU:       *gpu,
			Capture:   capture,
			SSHPort:   *sshPort,
			Logs:      logs,
			GuestLang: strings.TrimSpace(*guestLang),
			Start:     false,
		}
		if networkSet {
			netVal := *network
			opts.Network = &netVal
		}
		if issues := reims.ValidateCreateLocalized(opts, host.Inspect(cfg.DataRoot), loc); len(issues) > 0 {
			return fmt.Errorf("%s", issues[0].Message)
		}
		existingVMs, lerr := client.List(ctx)
		if lerr != nil {
			return fmt.Errorf("check existing VMs before create: %w", lerr)
		}
		if issue := reims.ValidateCreateTargetDir(cfg.XDGDataDir(), opts, existingVMs, cfg.Locale); issue != nil {
			return errors.New(issue.Message)
		}
		if removed, rerr := reims.CleanAbortedCreateDir(cfg.XDGDataDir(), opts, existingVMs); rerr != nil {
			return fmt.Errorf("clean unfinished VM directory: %w", rerr)
		} else if removed != "" {
			fmt.Fprintf(os.Stderr, "Removed unfinished directory from earlier interrupted create: %s\n", removed)
		}
		if installer.ShouldPrefetchOcBinaryData(active.Manifest.UtilCommit, active.Manifest.UtilVersion) {
			if err := installer.EnsureCachedAsset(ctx, cfg.XDGCacheDir(), installer.OcBinaryDataAsset, nil, nil); err != nil {
				fmt.Fprintf(os.Stderr, "OpenCore resource pre-fetch skipped (reims-ctl will retry): %v\n", err)
			}
		}
		if err := client.Create(ctx, opts, os.Stdout, os.Stderr); err != nil {
			return err
		}
		if postSet, ok := reims.PostCreateSetOptsWithCapture(opts, client.AllowsSetCapture()); ok {
			if serr := client.Set(ctx, postSet, os.Stdout, os.Stderr); serr != nil {
				fmt.Fprintf(os.Stderr, "Warning: could not apply post-create defaults: %v\n", serr)
			}
		}
		if opts.GuestLang != "" {
			vmDir := opts.Dir
			if d, serr := client.Show(ctx, name); serr == nil && d.Directory != "" {
				vmDir = d.Directory
			} else if vmDir == "" {
				vmDir = filepath.Join(cfg.XDGDataDir(), "reims-ctl", "vms", name)
			}
			if lerr := prep.ApplyGuestLang(ctx, vmDir, opts.GuestLang, false); lerr != nil {
				fmt.Fprintf(os.Stderr, "Warning: could not apply macOS language (%s): %v\n", opts.GuestLang, lerr)
			}
		}
		if startAfterCreate {
			if err := startVM(ctx, cfg, prep, name, viaWindow); err != nil {
				return err
			}
		}
		fmt.Println("\n" + i18n.T(loc, "vm.install_guide.title"))
		fmt.Println(i18n.T(loc, "vm.install_guide.step1"))
		fmt.Println(i18n.T(loc, "vm.install_guide.step2"))
		fmt.Println(i18n.T(loc, "vm.install_guide.step3", name))
		return nil
	case "import":
		fs := flag.NewFlagSet("vm import", flag.ContinueOnError)
		nameFlag := fs.String("name", "", "Optional VM name override (defaults to name in vm.toml)")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() < 1 {
			return fmt.Errorf("usage: lemon-unr vm import [--name <name>] <dir>")
		}
		vmDir := strings.TrimSpace(fs.Arg(0))
		info := reims.InspectVMFolder(vmDir, loc)
		existing, _ := reims.ReadVMsRegistry(cfg.XDGConfigDir())
		if list, lerr := client.List(ctx); lerr == nil {
			seen := make(map[string]bool, len(existing))
			for _, e := range existing {
				seen[strings.ToLower(e.Name)] = true
			}
			for _, vm := range list {
				if !seen[strings.ToLower(vm.Name)] {
					existing = append(existing, reims.VMRegistryEntry{Name: vm.Name, Dir: vm.Dir})
				}
			}
		}
		reims.AnnotateImportConflicts(&info, existing)
		if !info.Valid {
			return fmt.Errorf("%s", info.Error)
		}
		if info.AlreadyImported {
			return i18n.NewCodedError(loc, "E_VM_IMPORT_DUPLICATE_DIR", "import.err.already_imported", i18n.Vars{"name": info.ExistingName}, nil)
		}
		finalName := strings.TrimSpace(*nameFlag)
		if finalName == "" {
			finalName = info.AvailableName
			if finalName == "" {
				finalName = info.SuggestedName
			}
		}
		var rollbackCfg func()
		if info.ConfigName != "" && info.ConfigName != finalName {
			rb, _, uerr := reims.UpdateVMConfigName(info.Dir, finalName)
			if uerr != nil {
				return uerr
			}
			rollbackCfg = rb
		}
		rollbackReg, err := reims.RegisterVMFolder(cfg.XDGConfigDir(), finalName, info.Dir)
		if err != nil {
			if rollbackCfg != nil {
				rollbackCfg()
			}
			return err
		}
		if _, serr := client.Show(ctx, finalName); serr != nil {
			rollbackReg()
			if rollbackCfg != nil {
				rollbackCfg()
			}
			return i18n.NewCodedError(loc, "E_VM_IMPORT_VERIFY", "import.err.verify_failed", i18n.Vars{"detail": serr.Error()}, serr)
		}
		reims.AdoptLegacySidecars(info.Dir)
		if driver.ReadOwnerDriver(info.Dir) == "" {
			_ = driver.WriteOwnerDriver(info.Dir, driver.BuiltinReimsMacOSDriverID)
		}
		fmt.Println(i18n.T(loc, "vm.imported", finalName, info.Dir))
		return nil
	case "set":
		fs := flag.NewFlagSet("vm set", flag.ContinueOnError)
		cpus := fs.Int("cpus", 0, "vCPU count")
		mem := fs.String("memory", "", "RAM size")
		diskCache := fs.String("disk-cache", "", "Disk I/O cache mode (default, writeback, none, unsafe)")
		gpu := fs.String("gpu", "", "GPU selector or Vulkan ICD JSON")
		res := fs.String("resolution", "", "Window resolution WIDTHxHEIGHT")
		audioBackend := fs.String("audio-backend", "", "Audio backend (auto, dsound, none, wav)")
		networkFlag := fs.String("network", "", "Enable or disable NAT network (true/false)")
		sshPortFlag := fs.Int("ssh-port", -1, "Forward localhost TCP port to guest SSH (0 to disable)")
		guestLang := fs.String("guest-lang", "", "macOS boot/recovery language prev-lang:kbd (e.g. zh-Hans:0, en-US:0)")
		nestedVirt := fs.Bool("nested-virt", false, "Enable nested virtualization on the next cold start (macOS only)")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() < 1 {
			return fmt.Errorf("usage: lemon-unr vm set [flags] <name>")
		}
		setOpts := reims.SetOpts{
			Name:         fs.Arg(0),
			CPUs:         *cpus,
			Memory:       *mem,
			DiskCache:    strings.TrimSpace(*diskCache),
			GPU:          *gpu,
			Resolution:   *res,
			AudioBackend: strings.TrimSpace(*audioBackend),
			GuestLang:    strings.TrimSpace(*guestLang),
		}
		if rawNet := strings.TrimSpace(strings.ToLower(*networkFlag)); rawNet != "" {
			switch rawNet {
			case "true", "on", "1":
				v := true
				setOpts.Network = &v
			case "false", "off", "0":
				v := false
				setOpts.Network = &v
			default:
				return fmt.Errorf("invalid --network value %q (use true or false)", *networkFlag)
			}
		}
		if *sshPortFlag >= 0 {
			p := *sshPortFlag
			setOpts.SSHPort = &p
		}
		fs.Visit(func(f *flag.Flag) {
			if f.Name == "nested-virt" {
				v := *nestedVirt
				setOpts.NestedVirt = &v
			}
		})
		d, release, err := vmstart.LockVM(ctx, client, setOpts.Name)
		if err != nil {
			return err
		}
		defer release()
		if d.State == "stopped" && reims.HasSuspendState(d.Directory) {
			return i18n.NewCodedError(loc, "E_SET_VM_SUSPENDED", "err.suspend.action_blocked", i18n.Vars{"name": setOpts.Name}, nil)
		}
		if strings.TrimSpace(setOpts.DiskCache) != "" && !active.Manifest.HasCapability("win32-native-aio") {
			return errors.New(i18n.T(loc, "validate.disk_cache_requires_runtime"))
		}
		if issues := reims.ValidateSetLocalized(setOpts, d, host.Inspect(cfg.DataRoot), loc); len(issues) > 0 {
			return fmt.Errorf("%s", issues[0].Message)
		}
		_, err = vmstart.ApplyVMOptions(ctx, client, d, setOpts, os.Stdout, os.Stderr, host.ConnectedDisplays, func(locked reims.VMDetail) error {
			live := locked.State == "running" || locked.State == "paused"
			if lang := strings.TrimSpace(setOpts.GuestLang); lang != "" && lang != locked.GuestLang {
				return prep.ApplyGuestLang(ctx, locked.Directory, setOpts.GuestLang, live)
			}
			if !live && setOpts.Graphics != "" && setOpts.Graphics != locked.Graphics {
				prep.ReplayGuestLang(ctx, locked.Directory)
			}
			return nil
		})
		return err
	case "start":
		if len(args) < 2 {
			return fmt.Errorf("usage: lemon-unr vm start <name>")
		}
		return startVM(ctx, cfg, prep, args[1], viaWindow)
	case "stop":
		if len(args) < 2 {
			return fmt.Errorf("usage: lemon-unr vm stop <name>")
		}
		release, err := vmstart.LockVMForStop(ctx, client, args[1], false)
		if err != nil {
			return err
		}
		defer release()
		return client.Stop(ctx, args[1], os.Stdout, os.Stderr)
	case "suspend":
		if len(args) < 2 {
			return fmt.Errorf("usage: lemon-unr vm suspend <name>")
		}
		return suspendVM(ctx, cfg, prep, args[1])
	case "resume":
		if len(args) < 2 {
			return fmt.Errorf("usage: lemon-unr vm resume <name>")
		}
		return resumeVM(ctx, cfg, prep, args[1])
	case "discard-suspend":
		if len(args) < 2 {
			return fmt.Errorf("usage: lemon-unr vm discard-suspend <name>")
		}
		return discardSuspendVM(ctx, cfg, prep, args[1])
	case "eject":
		if len(args) < 2 {
			return fmt.Errorf("usage: lemon-unr vm eject <name>")
		}
		d, release, err := vmstart.LockVM(ctx, client, args[1])
		if err != nil {
			return err
		}
		defer release()
		if d.State == "stopped" && reims.HasSuspendState(d.Directory) {
			return i18n.NewCodedError(loc, "E_VM_EJECT_SUSPENDED", "err.suspend.action_blocked", i18n.Vars{"name": args[1]}, nil)
		}
		return client.Eject(ctx, args[1], os.Stdout, os.Stderr)
	case "type":
		// Paste as keystrokes: the text argument, else stdin.
		if len(args) < 2 {
			return fmt.Errorf("usage: lemon-unr vm type <name> [text]  (no text: read stdin)")
		}
		text := strings.Join(args[2:], " ")
		if len(args) < 3 {
			b, err := io.ReadAll(os.Stdin)
			if err != nil {
				return err
			}
			text = strings.TrimRight(string(b), "\r\n")
		}
		d, err := client.Show(ctx, args[1])
		if err != nil {
			return err
		}
		n, err := qmp.TypeIntoVM(ctx, d.Directory, text, nil)
		if err != nil {
			return err
		}
		fmt.Println(i18n.T(loc, "vm.typed", n))
		return nil
	case "resize":
		if len(args) < 3 {
			return fmt.Errorf("usage: lemon-unr vm resize <name> <size>  (e.g. 256G or +64G)")
		}
		d, release, err := vmstart.LockVM(ctx, client, args[1])
		if err != nil {
			return err
		}
		defer release()
		if d.State == "running" {
			return fmt.Errorf("%s", i18n.T(loc, "vm.resize.stop_first", args[1]))
		}
		if reims.HasSuspendState(d.Directory) {
			return i18n.NewCodedError(loc, "E_RESIZE_VM_SUSPENDED", "err.suspend.action_blocked", i18n.Vars{"name": args[1]}, nil)
		}
		diskPath := d.DiskPath()
		releaseDisk, err := client.LockDiskForWrite(ctx, args[1], diskPath)
		if err != nil {
			return err
		}
		defer releaseDisk()
		res, err := reims.ResizeDisk(ctx, active.QemuImgPath(), client.Env, diskPath, args[2], os.Stdout, os.Stderr)
		if err != nil {
			return err
		}
		fmt.Println(i18n.T(loc, "vm.resize.done",
			args[1], float64(res.OldVirtualBytes)/float64(1<<30), float64(res.NewVirtualBytes)/float64(1<<30), res.GuestExpandCmd))
		return nil
	case "compact":
		if len(args) < 2 {
			return fmt.Errorf("usage: lemon-unr vm compact <name>")
		}
		d, release, err := vmstart.LockVM(ctx, client, args[1])
		if err != nil {
			return err
		}
		defer release()
		if d.State == "running" {
			return fmt.Errorf("%s", i18n.T(loc, "vm.compact.stop_first", args[1]))
		}
		if reims.HasSuspendState(d.Directory) {
			return i18n.NewCodedError(loc, "E_COMPACT_VM_SUSPENDED", "err.suspend.action_blocked", i18n.Vars{"name": args[1]}, nil)
		}
		diskPath := d.DiskPath()
		releaseDisk, err := client.LockDiskForWrite(ctx, args[1], diskPath)
		if err != nil {
			return err
		}
		defer releaseDisk()
		res, err := reims.CompactDisk(ctx, active.QemuImgPath(), client.Env, diskPath, os.Stdout, os.Stderr)
		if err != nil {
			return err
		}
		fmt.Println(i18n.T(loc, "vm.compact.done",
			args[1], float64(res.BeforeBytes)/float64(1<<30), float64(res.AfterBytes)/float64(1<<30), float64(res.ReclaimedBytes)/float64(1<<30)))
		return nil
	default:
		return fmt.Errorf("unknown vm subcommand %q", strings.Join(args, " "))
	}
}

func cmdHost(cfg *config.Config, args []string) error {
	if len(args) == 0 || args[0] != "raw-disks" {
		return fmt.Errorf("usage: lemon-unr host raw-disks [--json]")
	}
	fs := flag.NewFlagSet("host raw-disks", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "Output JSON")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	list, err := host.ListRawPartitions(cfg.DataRoot)
	if err != nil {
		return err
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(list)
	}
	if len(list) == 0 {
		fmt.Println("No eligible unmounted raw partitions or offline disks found.")
		return nil
	}
	for _, c := range list {
		apfs := ""
		if c.IsAPFS {
			apfs = " [APFS]"
		}
		fmt.Printf("%-46s  %7.1f GiB  disk=%d part=%d%s\n", c.DevicePath, float64(c.SizeBytes)/float64(1<<30), c.DiskNumber, c.PartitionNumber, apfs)
	}
	return nil
}
