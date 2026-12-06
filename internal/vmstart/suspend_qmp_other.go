//go:build !windows

package vmstart

func qmpPlatformEndpointGone(error) bool { return false }
