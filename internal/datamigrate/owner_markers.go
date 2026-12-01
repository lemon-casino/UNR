package datamigrate

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/lemon-casino/UNR/internal/config"
	"github.com/lemon-casino/UNR/internal/driver"
)

// VMRoot is where reims-ctl keeps VM folders; the driver router scans the
// same folder.
func VMRoot(dataRoot string) string {
	return filepath.Join((&config.Config{DataRoot: dataRoot}).XDGDataDir(), "reims-ctl", "vms")
}

// backfillOwnerMarkers writes driver.OwnerMarkerFile into every VM folder
// that lacks one. Those VMs predate the marker and belong to the built-in
// macOS driver. With the marker on disk, a release that no longer ships
// that driver still lists them as needing a driver instead of losing them.
func backfillOwnerMarkers(dataRoot string) error {
	root := VMRoot(dataRoot)
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var errs []error
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(root, e.Name())
		if _, err := os.Stat(filepath.Join(dir, driver.OwnerMarkerFile)); err == nil {
			continue
		}
		// Only real VMs: reims-ctl writes vm.toml for each one. Leftover or
		// half-created folders stay unmarked.
		if _, err := os.Stat(filepath.Join(dir, "vm.toml")); err != nil {
			continue
		}
		if err := driver.WriteOwnerDriver(dir, driver.BuiltinReimsMacOSDriverID); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
