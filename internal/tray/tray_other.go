//go:build !windows && !linux

package tray

// Manager is a no-op stub on non-Windows platforms.
type Manager struct{}

func Start(_ []byte, _ string, _ Callbacks) (*Manager, error) {
	return &Manager{}, nil
}

func (m *Manager) UpdateTooltip(_ string)     {}
func (m *Manager) Notify(_, _ string, _ bool) {}
func (m *Manager) Close()                     {}
