package guesttools

import (
	"sync"
	"testing"
)

var shellFixtureMu sync.Mutex

func lockShellFixture(t *testing.T) {
	t.Helper()
	shellFixtureMu.Lock()
	t.Cleanup(shellFixtureMu.Unlock)
}
