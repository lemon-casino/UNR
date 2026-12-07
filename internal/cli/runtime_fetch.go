package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"

	"github.com/lemon-casino/UNR/internal/config"
	"github.com/lemon-casino/UNR/internal/i18n"
	"github.com/lemon-casino/UNR/internal/installer"
	rt "github.com/lemon-casino/UNR/internal/runtime"
)

// runtime available [--kind reims-vgpu|qemu-virtio|all] [--alpha]: published runtimes.
func cmdRuntimeAvailable(cfg *config.Config, loc i18n.Locale, args []string) error {
	fs := flag.NewFlagSet("runtime available", flag.ContinueOnError)
	alpha := alphaFlag(fs, cfg, "Include alpha runtimes")
	kindFlag := fs.String("kind", rt.DefaultKind, "Runtime kind: reims-vgpu | qemu-virtio | all")
	if err := fs.Parse(flagsFirst(args)); err != nil {
		return err
	}
	wantKind := strings.TrimSpace(*kindFlag)
	if strings.EqualFold(wantKind, "all") {
		wantKind = ""
	}
	list, err := rt.ListDefaultRemoteForKind(context.Background(), wantKind, *alpha)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		fmt.Println(i18n.T(loc, "runtime.remote.empty"))
		return nil
	}
	fmt.Printf("%-12s %-12s %-10s %-11s %9s  %s\n", "KIND", "COMMIT", "CHANNEL", "PUBLISHED", "SIZE", "INSTALLED")
	for _, r := range list {
		rk := r.Kind
		if rk == "" {
			rk = rt.DefaultKind
		}
		mark := ""
		if rt.IsInstalledForKind(cfg, rk, r.Commit) {
			mark = "*"
		}
		date := r.PublishedAt
		if len(date) >= 10 {
			date = date[:10]
		}
		fmt.Printf("%-12s %-12s %-10s %-11s %9s  %s\n", rk, r.Commit, r.Channel, date, humanBytes(r.ArchiveSize), mark)
	}
	return nil
}

// runtime fetch [commit|latest] [--kind reims-vgpu|qemu-virtio] [--alpha]: download, verify, install, activate.
func cmdRuntimeFetch(cfg *config.Config, loc i18n.Locale, args []string) error {
	fs := flag.NewFlagSet("runtime fetch", flag.ContinueOnError)
	alpha := alphaFlag(fs, cfg, "Allow alpha runtimes for \"latest\"")
	kindFlag := fs.String("kind", rt.DefaultKind, "Runtime kind: reims-vgpu | qemu-virtio")
	if err := fs.Parse(flagsFirst(args)); err != nil {
		return err
	}
	wantKind := strings.TrimSpace(*kindFlag)
	if wantKind == "" {
		wantKind = rt.DefaultKind
	}
	want := fs.Arg(0)
	if idx := strings.IndexByte(want, '/'); idx > 0 {
		wantKind = strings.TrimSpace(want[:idx])
		want = strings.TrimSpace(want[idx+1:])
	}
	explicit := want != "" && want != "latest"

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	src := rt.DefaultSource()
	list, err := rt.ListDefaultRemoteForKind(ctx, wantKind, *alpha || explicit)
	if err != nil {
		return err
	}
	r, err := rt.Pick(list, want)
	if err != nil {
		return err
	}
	rk := r.Kind
	if rk == "" {
		rk = wantKind
	}
	if !rt.IsInstalledForKind(cfg, rk, r.Commit) {
		fmt.Println(i18n.T(loc, "runtime.remote.downloading", r.Commit, r.Channel, humanBytes(r.ArchiveSize)))
		bar := newProgressLine()
		path, err := src.Download(ctx, *r, rt.DownloadsDir(cfg), func(done, total int64) {
			p := -1.0
			if total > 0 {
				p = float64(done) * 100 / float64(total)
			}
			bar.update(installer.Update{Kind: installer.KindProgress, Done: done, Total: total, Percent: p})
		})
		bar.finish()
		if errors.Is(err, context.Canceled) {
			fmt.Println(i18n.T(loc, "runtime.remote.paused"))
			return nil
		}
		if err != nil {
			return err
		}
		inst, err := rt.InstallFromArchive(cfg, path)
		if err != nil {
			if errors.Is(err, rt.ErrRuntimeInUse) {
				return i18n.NewCodedError(loc, "E_RUNTIME_IN_USE", "runtime.install_in_use", nil, err)
			}
			return err
		}
		_ = os.Remove(path)
		r.Commit = inst.Commit
		if inst.Kind != "" {
			rk = inst.Kind
		}
	}
	if err := activateRuntimeForKind(ctx, cfg, loc, rk, r.Commit); err != nil {
		return err
	}
	fmt.Println(i18n.T(loc, "runtime.activated", rk+"/"+r.Commit))
	return nil
}

// alphaFlag registers --alpha, defaulting to the configured channel, and
// --candidate as an alias for scripts written before the rename.
func alphaFlag(fs *flag.FlagSet, cfg *config.Config, usage string) *bool {
	v := fs.Bool("alpha", rt.NormalizeChannel(cfg.RuntimeChannel) == rt.ChannelAlpha, usage)
	fs.BoolVar(v, "candidate", *v, "Deprecated alias of --alpha")
	return v
}

// flagsFirst moves "-x" (and "--flag value") arguments before positional ones, so
// "fetch latest --alpha" and "available --kind qemu-virtio" both work cleanly.
func flagsFirst(args []string) []string {
	var flags, rest []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if len(a) > 1 && a[0] == '-' {
			flags = append(flags, a)
			if (a == "--kind" || a == "-kind") && i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
		} else {
			rest = append(rest, a)
		}
	}
	return append(flags, rest...)
}
