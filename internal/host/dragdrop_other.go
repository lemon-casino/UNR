//go:build !windows

package host

type winDragDropRunner struct{}

func startWinDragDropRunner(_ *DragDropBridge) (*winDragDropRunner, error) {
	return &winDragDropRunner{}, nil
}

func (r *winDragDropRunner) Close() {}
