//go:build !windows && !linux

package host

import "time"

func SampleHostCPU() (HostCPUSample, error) {
	return HostCPUSample{SampledAt: time.Now()}, nil
}

func ReadCPUModelName() string {
	return ""
}

func SampleHostMemory() HostMemoryLive {
	return HostMemoryLive{}
}

func SampleDiskSpace(path string) DiskSpaceLive {
	return DiskSpaceLive{}
}
