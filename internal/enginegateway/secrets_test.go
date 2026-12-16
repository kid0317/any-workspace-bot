package enginegateway

import (
	"strings"
	"testing"
)

func TestSecretFilterMasksAcrossStreamingFragments(t *testing.T) {
	key := "sk-fixture-secret-123456"
	f := NewSecretFilter(key)
	var result strings.Builder
	for _, part := range []string{"hello sk-fixture-", "secret-123", "456 end"} {
		result.WriteString(f.Delta(part))
	}
	result.WriteString(f.Flush())
	if result.String() != "hello [REDACTED] end" {
		t.Fatal("streaming credential fragments escaped the filter")
	}
	if f.Text("value="+key) != "value=[REDACTED]" {
		t.Fatal("final credential escaped the filter")
	}
}
