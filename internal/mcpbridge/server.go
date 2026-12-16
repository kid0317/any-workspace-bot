// Package mcpbridge exposes the existing Go tool broker through HTTP MCP.
// It owns neither business credentials nor tool implementations.
package mcpbridge

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/kid0317/any-workspace-bot/internal/enginegateway"
	"github.com/kid0317/any-workspace-bot/internal/toolcatalog"
)

type Server struct {
	endpoint string
	mu       sync.Mutex
	leases   map[string]*Lease
}

type Lease struct {
	server                   *Server
	token, runID, generation string
	broker                   enginegateway.ToolBroker
	specs                    []enginegateway.ToolSpec
	names                    map[string]string
	ctx                      context.Context
	cancel                   context.CancelFunc
	mu                       sync.Mutex
	closed                   bool
}

func New(endpoint string) *Server {
	return &Server{endpoint: endpoint, leases: make(map[string]*Lease)}
}

func (s *Server) Register(ctx context.Context, runID, generation string, broker enginegateway.ToolBroker) (*Lease, error) {
	if s.endpoint == "" || runID == "" || generation == "" || broker == nil {
		return nil, errors.New("tool_registration_invalid")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var random [32]byte
	if _, err := rand.Read(random[:]); err != nil {
		return nil, errors.New("tool_capability_failed")
	}
	runCtx, cancel := context.WithCancel(ctx)
	l := &Lease{server: s, token: hex.EncodeToString(random[:]), runID: runID, generation: generation, broker: broker, ctx: runCtx, cancel: cancel, names: make(map[string]string)}
	for _, spec := range broker.Catalog() {
		if (spec.Namespace != "feishu" && spec.Namespace != "schedule" && spec.Namespace != "history") || spec.Name == "" || strings.Contains(spec.Name, ".") || !json.Valid(spec.InputSchema) {
			cancel()
			return nil, errors.New("tool_catalog_invalid")
		}
		if _, exists := l.names[spec.Name]; exists {
			cancel()
			return nil, errors.New("tool_catalog_duplicate")
		}
		l.specs = append(l.specs, spec)
		l.names[spec.Name] = spec.Namespace + "." + spec.Name
	}
	s.mu.Lock()
	s.leases[l.token] = l
	s.mu.Unlock()
	context.AfterFunc(runCtx, l.Revoke)
	return l, nil
}

func (l *Lease) Params() map[string]any {
	names := make([]string, 0, len(l.specs))
	for _, spec := range l.specs {
		names = append(names, spec.Name)
	}
	return map[string]any{"endpoint": l.server.endpoint, "capability": l.token, "names": names}
}

// Revoke closes admission before cancellation. Existing requests retain their
// original broker and context; a new Run never inherits this capability.
func (l *Lease) Revoke() {
	l.mu.Lock()
	l.closed = true
	l.cancel()
	l.mu.Unlock()
	l.server.mu.Lock()
	delete(l.server.leases, l.token)
	l.server.mu.Unlock()
}

func (l *Lease) enter() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || l.ctx.Err() != nil {
		return false
	}
	return true
}

func (s *Server) Handler() http.Handler { return http.HandlerFunc(s.serveHTTP) }

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

func reply(w http.ResponseWriter, id json.RawMessage, result any, code int, message string) {
	w.Header().Set("Content-Type", "application/json")
	response := map[string]any{"jsonrpc": "2.0", "id": id}
	if code != 0 {
		response["error"] = map[string]any{"code": code, "message": message}
	} else {
		response["result"] = result
	}
	_ = json.NewEncoder(w).Encode(response)
}

// MCP requires an object root; the pinned native runtimes also need its typed
// properties to preserve numbers and nested objects in closed object unions.
// Codex and MCP share one projection while keeping canonical oneOf unchanged.
func inputSchema(raw json.RawMessage) json.RawMessage {
	encoded, err := toolcatalog.WireInputSchema(raw)
	if err != nil {
		return raw
	}
	return encoded
}

func (s *Server) serveHTTP(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	s.mu.Lock()
	l := s.leases[token]
	s.mu.Unlock()
	if l == nil || !l.enter() {
		http.Error(w, "tool capability expired", http.StatusUnauthorized)
		return
	}
	// MCP requests may outlive the product health endpoint's short write timeout.
	// Override only this response, retaining normal limits on every other route.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	if r.Method == http.MethodDelete {
		w.WriteHeader(http.StatusOK)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST, DELETE")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 8*1024*1024+1))
	var req request
	if err != nil || len(body) > 8*1024*1024 || json.Unmarshal(body, &req) != nil || req.JSONRPC != "2.0" {
		reply(w, nil, nil, -32700, "invalid MCP request")
		return
	}
	if len(req.ID) == 0 || string(req.ID) == "null" {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	switch req.Method {
	case "initialize":
		var params struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &params)
		version := params.ProtocolVersion
		if version != "2024-11-05" && version != "2025-03-26" && version != "2025-06-18" {
			version = "2025-03-26"
		}
		reply(w, req.ID, map[string]any{"protocolVersion": version, "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]string{"name": "any-workspace-tools", "version": "1"}}, 0, "")
	case "ping":
		reply(w, req.ID, map[string]any{}, 0, "")
	case "tools/list":
		tools := make([]map[string]any, 0, len(l.specs))
		for _, spec := range l.specs {
			tools = append(tools, map[string]any{"name": spec.Name, "description": spec.Description, "inputSchema": inputSchema(spec.InputSchema)})
		}
		reply(w, req.ID, map[string]any{"tools": tools}, 0, "")
	case "tools/call":
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if json.Unmarshal(req.Params, &params) != nil || l.names[params.Name] == "" {
			reply(w, req.ID, nil, -32602, "tool is not in the current catalog")
			return
		}
		if len(params.Arguments) == 0 {
			params.Arguments = json.RawMessage(`{}`)
		}
		id := string(req.ID)
		var textID string
		if json.Unmarshal(req.ID, &textID) == nil {
			id = textID
		}
		ctx, cancel := context.WithCancel(r.Context())
		stop := context.AfterFunc(l.ctx, cancel)
		defer stop()
		defer cancel()
		result, err := l.broker.Call(ctx, enginegateway.ToolCall{CallID: fmt.Sprintf("mcp:%s:%s", l.generation, id), NativeCallID: id, CanonicalName: l.names[params.Name], Arguments: params.Arguments})
		if err != nil {
			reply(w, req.ID, map[string]any{"isError": true, "content": []map[string]string{{"type": "text", "text": "tool execution failed or was cancelled"}}}, 0, "")
			return
		}
		reply(w, req.ID, map[string]any{"isError": !result.Success, "content": []map[string]string{{"type": "text", "text": result.Text}}}, 0, "")
	default:
		reply(w, req.ID, nil, -32601, "MCP method unsupported")
	}
}
