//go:build !windows

package host

// ListRawPartitions returns eligible unmounted partitions or offline whole disks.
// Currently only Windows raw device passthrough is implemented.
func ListRawPartitions(dataRoot string) ([]RawDiskCandidate, error) {
	return nil, nil
}
