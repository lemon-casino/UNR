//go:build !windows

package host

import (
	"errors"
	"image"
)

// CaptureProcessWindow is implemented on Windows only.
func CaptureProcessWindow(_ uint32) (image.Image, error) {
	return nil, errors.New("window capture not supported on this platform")
}
