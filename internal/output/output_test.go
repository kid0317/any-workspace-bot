package output

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestSegmentsAndClean(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		want       []string
	}{
		{"plain", " 第一行\n第二行 ", []string{"第一行\n第二行"}},
		{"markers", "控制前言[[SEND]] 第一段 [[SEND]]  [[SEND]] 第二段 ", []string{"第一段", "第二段"}},
		{"empty", "  ", nil},
		{"empty-markers", "控制前言[[SEND]]  [[SEND]]", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := Segments(tc.text)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("segments=%q want=%q", got, tc.want)
			}
			if clean := Clean(tc.text); clean != strings.Join(tc.want, "\n\n") {
				t.Fatalf("clean=%q", clean)
			}
		})
	}
}

func TestRenderCardKeepsProgressAndFinalSeparate(t *testing.T) {
	card := RenderCard("模拟处理中", "控制前言[[SEND]]【模拟回复】本轮：甲[[SEND]]上一轮：乙", "succeeded")
	var value struct {
		Header struct {
			Title struct {
				Content string `json:"content"`
			} `json:"title"`
		} `json:"header"`
		Elements []struct {
			Tag  string `json:"tag"`
			Text *struct {
				Content string `json:"content"`
			} `json:"text"`
		} `json:"elements"`
	}
	if err := json.Unmarshal([]byte(card), &value); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(value.Header.Title.Content, "模拟") || !strings.Contains(value.Header.Title.Content, "完成") {
		t.Fatal(value.Header.Title.Content)
	}
	var regions []string
	for _, e := range value.Elements {
		if e.Text != nil {
			regions = append(regions, e.Text.Content)
		}
	}
	if len(regions) != 2 || !strings.Contains(regions[0], "模拟处理中") || strings.Contains(regions[0], "上一轮") || !strings.Contains(regions[1], "本轮：甲") || !strings.Contains(regions[1], "上一轮：乙") {
		t.Fatalf("regions=%q", regions)
	}
	if strings.Contains(card, "[[SEND]]") || strings.Contains(card, "控制前言") {
		t.Fatal("control markers leaked into card")
	}
	for _, state := range []string{"running", "cancelled", "failed"} {
		if !json.Valid([]byte(RenderCard("", "", state))) {
			t.Fatalf("invalid card state %s", state)
		}
	}
}
