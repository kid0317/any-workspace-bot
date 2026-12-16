package codex

import "time"

func (a *Adapter) requestTimeout() time.Duration {
	if a.NativeRequestTimeout > 0 {
		return a.NativeRequestTimeout
	}
	return 30 * time.Second
}
