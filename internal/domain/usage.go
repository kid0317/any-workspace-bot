package domain

// SessionUsage sums only reported counters. Cache counters describe native
// accounting and are never added to input/output or used to invent a price.
type SessionUsage struct {
	Runs             int            `json:"runs"`
	CompleteRuns     int            `json:"complete_runs"`
	InputTokens      *int64         `json:"input_tokens"`
	OutputTokens     *int64         `json:"output_tokens"`
	CacheReadTokens  *int64         `json:"cache_read_tokens"`
	CacheWriteTokens *int64         `json:"cache_write_tokens"`
	Sources          map[string]int `json:"sources"`
}

func (s *SessionUsage) Add(u *Usage) {
	s.Runs++
	if u == nil {
		return
	}
	if u.InputTokens != nil && u.OutputTokens != nil {
		s.CompleteRuns++
	}
	if s.Sources == nil {
		s.Sources = map[string]int{}
	}
	s.Sources[u.Source]++
	for _, v := range []struct {
		total **int64
		value *int64
	}{{&s.InputTokens, u.InputTokens}, {&s.OutputTokens, u.OutputTokens}, {&s.CacheReadTokens, u.CacheReadTokens}, {&s.CacheWriteTokens, u.CacheWriteTokens}} {
		if v.value == nil {
			continue
		}
		if *v.total == nil {
			*v.total = new(int64)
		}
		**v.total += *v.value
	}
}
