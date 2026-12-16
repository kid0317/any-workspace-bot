package worker

import "errors"

var ErrRestarting = errors.New("service_restart_in_progress")

func (m *Manager) beginAdmission() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.maintenance {
		return false
	}
	m.accepting++
	return true
}
func (m *Manager) endAdmission() { m.mu.Lock(); m.accepting--; m.mu.Unlock() }

// BeginMaintenance makes the idle check and intake pause one atomic operation.
// Retained idle channel owners are deliberately not counted as outstanding work.
func (m *Manager) BeginMaintenance() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.accepting > 0 {
		return false
	}
	if m.maintenance {
		return true
	}
	for _, w := range m.workers {
		w.mu.Lock()
		busy := w.active || w.barrier || len(w.queue) > 0 || len(w.controls) > 0
		w.mu.Unlock()
		if busy {
			return false
		}
	}
	m.maintenance = true
	return true
}
func (m *Manager) ResumeAdmission() { m.mu.Lock(); m.maintenance = false; m.mu.Unlock() }
