// Package tools binds the shared business executor to one product Run.
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"

	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/enginegateway"
	"github.com/kid0317/any-workspace-bot/internal/feishuaction"
	"github.com/kid0317/any-workspace-bot/internal/toolcatalog"
)

type Executor func(context.Context, feishuaction.Route, toolcatalog.ToolCall) (toolcatalog.ToolResult, error)

type Broker struct {
	ctx              context.Context
	cancel           context.CancelFunc
	sessionID, runID string
	route            feishuaction.Route
	catalog          []enginegateway.ToolSpec
	catalogNames     map[string]struct{}
	executors        map[string]Executor
	mu               sync.Mutex
	closed           bool
	active           int
	drained          chan struct{}
}

func New(ctx context.Context, session domain.Session, run domain.Run, route feishuaction.Route, execute Executor) (*Broker, error) {
	return NewRouted(ctx, session, run, route, map[string]Executor{"feishu": execute})
}

func NewRouted(ctx context.Context, session domain.Session, run domain.Run, route feishuaction.Route, executors map[string]Executor) (*Broker, error) {
	catalog, err := toolcatalog.Resolve(session.Profile.ToolCatalog)
	if err != nil {
		return nil, err
	}
	if len(catalog) == 0 || len(executors) == 0 || session.ID == "" || run.ID == "" || run.SessionID != session.ID || run.AppID != session.AppID || run.ChannelID != session.ChannelID || route.AppID != session.AppID || route.Reply.Type != "chat_id" || route.Reply.ID == "" {
		return nil, errors.New("tool_route_invalid")
	}
	names := make(map[string]struct{}, len(catalog))
	for _, spec := range catalog {
		canonical := spec.Namespace + "." + spec.Name
		if executors[spec.Namespace] == nil {
			return nil, errors.New("tool_route_invalid")
		}
		names[canonical] = struct{}{}
	}
	bound, cancel := context.WithCancel(ctx)
	return &Broker{ctx: bound, cancel: cancel, sessionID: session.ID, runID: run.ID, route: route, catalog: catalog, catalogNames: names, executors: executors, drained: make(chan struct{})}, nil
}

func (b *Broker) Catalog() []enginegateway.ToolSpec {
	copy := make([]enginegateway.ToolSpec, len(b.catalog))
	for i, spec := range b.catalog {
		copy[i] = spec
		copy[i].InputSchema = append(json.RawMessage(nil), spec.InputSchema...)
	}
	return copy
}

func (b *Broker) Call(ctx context.Context, call enginegateway.ToolCall) (enginegateway.ToolResult, error) {
	canonical, ok := toolcatalog.Canonical(call.CanonicalName)
	if !ok || call.CallID == "" || !json.Valid(call.Arguments) {
		return enginegateway.ToolResult{}, errors.New("tool_call_invalid")
	}
	if _, ok := b.catalogNames[canonical]; !ok {
		return enginegateway.ToolResult{}, errors.New("tool_call_invalid")
	}
	namespace, _, _ := strings.Cut(canonical, ".")
	execute := b.executors[namespace]
	if execute == nil {
		return enginegateway.ToolResult{}, errors.New("tool_call_invalid")
	}
	b.mu.Lock()
	if b.closed || b.ctx.Err() != nil || ctx.Err() != nil {
		b.mu.Unlock()
		return enginegateway.ToolResult{}, errors.New("tool_run_closed")
	}
	b.active++
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.active--
		if b.closed && b.active == 0 {
			close(b.drained)
		}
	}()
	callCtx, cancel := context.WithCancel(b.ctx)
	stop := context.AfterFunc(ctx, cancel)
	defer stop()
	defer cancel()
	result, err := execute(callCtx, b.route, toolcatalog.ToolCall{SessionID: b.sessionID, RunID: b.runID, CallID: call.CallID, Tool: canonical, Arguments: call.Arguments})
	text := ""
	if len(result.ContentItems) > 0 {
		text = result.ContentItems[0].Text
	}
	return enginegateway.ToolResult{Success: result.Success, Text: text}, err
}

// Close prevents new work, cancels entered calls and waits for their cleanup.
func (b *Broker) Close(ctx context.Context) error {
	b.mu.Lock()
	if !b.closed {
		b.closed = true
		b.cancel()
		if b.active == 0 {
			close(b.drained)
		}
	}
	b.mu.Unlock()
	select {
	case <-b.drained:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
