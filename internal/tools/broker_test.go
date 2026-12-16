package tools

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/enginegateway"
	"github.com/kid0317/any-workspace-bot/internal/feishuaction"
	"github.com/kid0317/any-workspace-bot/internal/toolcatalog"
)

func TestBrokerBindsCurrentRunAndRejectsUnknownTools(t *testing.T) {
	var writes atomic.Int32
	execute := func(_ context.Context, route feishuaction.Route, call toolcatalog.ToolCall) (toolcatalog.ToolResult, error) {
		writes.Add(1)
		if route.AppID != "app" || route.Reply.ID != "chat" || route.OwnerOpenID != "actor" || call.SessionID != "session" || call.RunID != "run" || call.Tool != "feishu.doc_read" {
			t.Fatal("host route was not preserved")
		}
		return toolcatalog.ToolResult{Success: true, ContentItems: []toolcatalog.ToolContentItem{{Type: "inputText", Text: "read result"}}}, nil
	}
	s := domain.Session{ID: "session", AppID: "app", ChannelID: "channel", Profile: domain.Profile{ToolCatalog: toolcatalog.Version}}
	r := domain.Run{ID: "run", SessionID: s.ID, AppID: s.AppID, ChannelID: s.ChannelID}
	b, err := New(context.Background(), s, r, feishuaction.Route{AppID: "app", Reply: domain.ReplyTarget{Type: "chat_id", ID: "chat"}, OwnerOpenID: "actor"}, execute)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Catalog()) != 28 {
		t.Fatal("incomplete catalog")
	}
	call := enginegateway.ToolCall{CallID: "1", CanonicalName: "doc_read", Arguments: json.RawMessage(`{"document_url":"https://example.invalid/docx/test"}`)}
	result, err := b.Call(context.Background(), call)
	if err != nil || !result.Success || result.Text != "read result" {
		t.Fatalf("result: %+v %v", result, err)
	}
	call.CanonicalName = "schedule.create"
	if _, err := b.Call(context.Background(), call); err == nil || writes.Load() != 1 {
		t.Fatal("out-of-catalog action executed")
	}
	if err := b.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	call.CanonicalName = "doc_read"
	if _, err := b.Call(context.Background(), call); err == nil || writes.Load() != 1 {
		t.Fatal("terminal action executed")
	}
}

func TestBrokerCloseCancelsAndDrainsEnteredCall(t *testing.T) {
	entered := make(chan struct{})
	execute := func(ctx context.Context, _ feishuaction.Route, _ toolcatalog.ToolCall) (toolcatalog.ToolResult, error) {
		close(entered)
		<-ctx.Done()
		return toolcatalog.ToolResult{}, ctx.Err()
	}
	s := domain.Session{ID: "session", AppID: "app", ChannelID: "channel", Profile: domain.Profile{ToolCatalog: toolcatalog.Version}}
	b, err := New(context.Background(), s, domain.Run{ID: "run", SessionID: s.ID, AppID: s.AppID, ChannelID: s.ChannelID}, feishuaction.Route{AppID: "app", Reply: domain.ReplyTarget{Type: "chat_id", ID: "chat"}}, execute)
	if err != nil {
		t.Fatal(err)
	}
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		_, _ = b.Call(context.Background(), enginegateway.ToolCall{CallID: "1", CanonicalName: "doc_read", Arguments: json.RawMessage(`{}`)})
	}()
	<-entered
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := b.Close(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-finished:
	case <-ctx.Done():
		t.Fatal("entered action did not finish")
	}
}

func TestBrokerRoutesOnlyCatalogMembersByNamespace(t *testing.T) {
	var feishuCalls, scheduleCalls atomic.Int32
	executor := func(counter *atomic.Int32, want string) Executor {
		return func(_ context.Context, _ feishuaction.Route, call toolcatalog.ToolCall) (toolcatalog.ToolResult, error) {
			counter.Add(1)
			if call.Tool != want {
				t.Fatalf("tool=%s want=%s", call.Tool, want)
			}
			return toolcatalog.ToolResult{Success: true, ContentItems: []toolcatalog.ToolContentItem{{Type: "inputText", Text: want}}}, nil
		}
	}
	s := domain.Session{ID: "session", AppID: "app", ChannelID: "channel", Profile: domain.Profile{ToolCatalog: toolcatalog.FullVersion}}
	r := domain.Run{ID: "run", SessionID: s.ID, AppID: s.AppID, ChannelID: s.ChannelID}
	b, err := NewRouted(context.Background(), s, r, feishuaction.Route{AppID: "app", Reply: domain.ReplyTarget{Type: "chat_id", ID: "chat"}}, map[string]Executor{
		"feishu":   executor(&feishuCalls, toolcatalog.FeishuToolDocRead),
		"schedule": executor(&scheduleCalls, toolcatalog.ScheduleToolListOwn),
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, call := range []enginegateway.ToolCall{
		{CallID: "1", CanonicalName: "doc_read", Arguments: json.RawMessage(`{"document_url":"https://example.invalid/docx/test"}`)},
		{CallID: "2", CanonicalName: "schedule.list_own", Arguments: json.RawMessage(`{}`)},
	} {
		if result, callErr := b.Call(context.Background(), call); callErr != nil || !result.Success {
			t.Fatalf("call=%s result=%+v err=%v", call.CanonicalName, result, callErr)
		}
	}
	if feishuCalls.Load() != 1 || scheduleCalls.Load() != 1 {
		t.Fatalf("routes feishu=%d schedule=%d", feishuCalls.Load(), scheduleCalls.Load())
	}

	feishuOnly := s
	feishuOnly.Profile.ToolCatalog = toolcatalog.Version
	b2, err := NewRouted(context.Background(), feishuOnly, r, feishuaction.Route{AppID: "app", Reply: domain.ReplyTarget{Type: "chat_id", ID: "chat"}}, map[string]Executor{
		"feishu":   executor(&feishuCalls, toolcatalog.FeishuToolDocRead),
		"schedule": executor(&scheduleCalls, toolcatalog.ScheduleToolListOwn),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b2.Call(context.Background(), enginegateway.ToolCall{CallID: "3", CanonicalName: "schedule.list_own", Arguments: json.RawMessage(`{}`)}); err == nil {
		t.Fatal("schedule call escaped feishu-only catalog")
	}
}
