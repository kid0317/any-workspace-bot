package domain

import "testing"

func TestUsageTotalsReportPartialDataAndDoNotAddCacheToInput(t *testing.T) {
	n, cached, out := int64(9007199254740993), int64(10), int64(7)
	var sum SessionUsage
	sum.Add(&Usage{InputTokens: &n, OutputTokens: &out, CacheReadTokens: &cached, Source: "native"})
	sum.Add(nil)
	sum.Add(&Usage{OutputTokens: &out, Source: "sdk"})
	if sum.Runs != 3 || sum.CompleteRuns != 1 || sum.InputTokens == nil || *sum.InputTokens != n || sum.OutputTokens == nil || *sum.OutputTokens != 14 || *sum.CacheReadTokens != 10 || sum.Sources["native"] != 1 || sum.Sources["sdk"] != 1 {
		t.Fatalf("bad partial usage: %+v", sum)
	}
}
