package worker

import "github.com/kid0317/any-workspace-bot/internal/runlog"

func (m *Manager) journal(run string) (func(string, any), func()) {
	if m.options.RunLogDirectory == "" {
		return func(string, any) {}, func() {}
	}
	var secrets []string
	if m.options.Secrets != nil {
		secrets = m.options.Secrets()
	}
	w, err := runlog.Open(m.options.RunLogDirectory, run, secrets)
	if err != nil {
		m.logger.Error("run_log_open_failed", "run_id", run)
		return func(string, any) {}, func() {}
	}
	failed := false
	return func(kind string, value any) {
			if !failed && w.Append(kind, value) != nil {
				failed = true
				m.logger.Error("run_log_write_failed", "run_id", run)
			}
		}, func() {
			if w.Close() != nil {
				m.logger.Error("run_log_close_failed", "run_id", run)
			}
		}
}
