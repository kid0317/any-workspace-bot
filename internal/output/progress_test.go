package output

import (
	"strings"
	"testing"
)

func TestProgressPreviewRetainsLatestStageAfterBudget(t *testing.T) {
	latest := "正在核对最后阶段"
	got := ProgressPreview(strings.Repeat("早期进展。", 1500) + latest)
	if !strings.HasSuffix(got, latest) || !strings.Contains(got, "最近进展节选") || WireSize("text", got) > 2048 {
		t.Fatal(got)
	}
}

func TestPublicProgressCorrectsSnapshotsAndKeepsToolOrder(t *testing.T) {
	var p PublicProgress
	p.Message("a", "先检查")
	p.Message("a", "先检查文件")
	p.Append("正在执行工具")
	p.Message("a", "先检查文件。")
	p.Message("b", "已经查到结果")
	if got := p.Text(); got != "先检查文件。\n正在执行工具\n已经查到结果" {
		t.Fatal(got)
	}
}
