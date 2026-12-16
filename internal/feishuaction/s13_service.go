package feishuaction

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/storage"
	"github.com/kid0317/any-workspace-bot/internal/toolcatalog"
)

const confirmationTTL = 10 * time.Minute

var s13DocumentToolNames = map[string]struct{}{
	toolcatalog.FeishuToolDocInfoGet:            {},
	toolcatalog.FeishuToolDocBlocksList:         {},
	toolcatalog.FeishuToolDocBlockGet:           {},
	toolcatalog.FeishuToolDocContentInsert:      {},
	toolcatalog.FeishuToolDocBlockTextReplace:   {},
	toolcatalog.FeishuToolDocBlockStyleUpdate:   {},
	toolcatalog.FeishuToolDocTableUpdate:        {},
	toolcatalog.FeishuToolDocGridUpdate:         {},
	toolcatalog.FeishuToolDocTaskUpdate:         {},
	toolcatalog.FeishuToolDocBlocksDelete:       {},
	toolcatalog.FeishuToolDocMediaInsert:        {},
	toolcatalog.FeishuToolDocMediaReplace:       {},
	toolcatalog.FeishuToolDocCommentsList:       {},
	toolcatalog.FeishuToolDocCommentCreate:      {},
	toolcatalog.FeishuToolDocCommentReply:       {},
	toolcatalog.FeishuToolDocCommentResolve:     {},
	toolcatalog.FeishuToolDocPermissionsGet:     {},
	toolcatalog.FeishuToolDocCollaboratorsList:  {},
	toolcatalog.FeishuToolDocCollaboratorAdd:    {},
	toolcatalog.FeishuToolDocCollaboratorUpdate: {},
	toolcatalog.FeishuToolDocCollaboratorRemove: {},
	toolcatalog.FeishuToolDocPublicAccessSet:    {},
	toolcatalog.FeishuToolDocExportStart:        {},
	toolcatalog.FeishuToolDocExportGet:          {},
}

var s13PreviewApplyTools = map[string]struct{}{
	toolcatalog.FeishuToolDocBlocksDelete:       {},
	toolcatalog.FeishuToolDocCollaboratorAdd:    {},
	toolcatalog.FeishuToolDocCollaboratorUpdate: {},
	toolcatalog.FeishuToolDocCollaboratorRemove: {},
	toolcatalog.FeishuToolDocPublicAccessSet:    {},
}

type confirmationPayload struct {
	Tool       string          `json:"tool"`
	DocumentID string          `json:"document_id"`
	Arguments  json.RawMessage `json:"arguments"`
	Before     json.RawMessage `json:"before"`
	ExpiresAt  int64           `json:"expires_at"`
}

func isS13DocumentTool(tool string) bool {
	_, ok := s13DocumentToolNames[tool]
	return ok
}

func (s Service) executeS13DocumentAction(ctx context.Context, route Route, call toolcatalog.ToolCall, client Client, startExternal func() (toolcatalog.ToolResult, bool), claimed bool) (toolcatalog.ToolResult, storage.ActionState, bool, error) {
	documentClient, ok := client.(domain.DocumentActionClient)
	if !ok {
		return actionResult(toolFailure("document capability is unavailable for the current Feishu App"), storage.ActionRejected, claimed)
	}
	request, preview, err := s.prepareS13Request(route, call)
	if err != nil {
		return actionResult(toolFailure(err.Error()), storage.ActionRejected, claimed)
	}
	if request.File != nil {
		defer request.File.Close()
	}
	if result, ok := startExternal(); !ok {
		return actionResult(result, storage.ActionUnknown, claimed)
	}
	response, err := documentClient.ExecuteDocumentAction(ctx, request)
	if err != nil {
		// The API maps Feishu 1069302 to this known, side-effect-free rejection.
		// Keep its actionable meaning without exposing arbitrary SDK error text.
		if call.Tool == toolcatalog.FeishuToolDocCommentReply && err.Error() == "this comment does not accept additional replies; whole-document comments created by doc_comment_create have this Feishu limitation, so create a new whole-document comment instead" {
			return actionResult(toolFailure("comment_section_unsupported: this comment does not support replies; use doc_comment_create to add a new whole-document comment instead"), storage.ActionRejected, claimed)
		}
		return actionResult(toolFailure("document action failed: "+safeActionError(err)), actionExternalFailureState(err), claimed)
	}
	if len(response) == 0 || !json.Valid(response) {
		return actionResult(toolFailure("document action returned an invalid result"), storage.ActionUnknown, claimed)
	}
	if call.Tool == toolcatalog.FeishuToolDocExportStart || call.Tool == toolcatalog.FeishuToolDocExportGet {
		response, err = s.secureS13ExportTicket(route, call, response)
		if err != nil {
			return actionResult(toolFailure("document export continuation could not be secured"), storage.ActionUnknown, claimed)
		}
	}
	if preview {
		token, err := s.sealConfirmation(route, call, request, response)
		if err != nil {
			return actionResult(toolFailure("document preview could not be secured"), storage.ActionUnknown, claimed)
		}
		var result map[string]any
		if err := json.Unmarshal(response, &result); err != nil {
			return actionResult(toolFailure("document preview was invalid"), storage.ActionUnknown, claimed)
		}
		result["confirmation_token"] = token
		result["next_action"] = map[string]any{"tool": call.Tool, "arguments": map[string]any{"mode": "apply", "confirmation_token": token}}
		response, _ = json.Marshal(result)
	}
	return actionResult(toolSuccess(string(response)), storage.ActionSucceeded, claimed)
}

func (s Service) prepareS13Request(route Route, call toolcatalog.ToolCall) (domain.DocumentActionRequest, bool, error) {
	request := domain.DocumentActionRequest{Tool: call.Tool, Arguments: append(json.RawMessage(nil), call.Arguments...), ActorOpenID: route.OwnerOpenID, ChannelKey: route.ChannelKey, WorkspaceDir: route.WorkspaceDir, Reply: route.Reply}
	var raw map[string]json.RawMessage
	if !decodeArguments(call.Arguments, &raw) {
		return request, false, fmt.Errorf("document parameters are invalid")
	}
	for _, forbidden := range []string{"app_id", "app_secret", "access_token", "tenant_access_token", "chat_id", "open_id"} {
		if _, exists := raw[forbidden]; exists {
			return request, false, fmt.Errorf("document parameters contain a forbidden routing or credential field")
		}
	}
	if _, guarded := s13PreviewApplyTools[call.Tool]; guarded {
		mode, ok := rawString(raw["mode"])
		if !ok {
			return request, false, fmt.Errorf("document action mode is invalid")
		}
		switch mode {
		case "preview":
			request.Preview = true
		case "apply":
			token, ok := rawString(raw["confirmation_token"])
			if !ok || token == "" {
				return request, false, fmt.Errorf("confirmation token is invalid")
			}
			payload, err := s.openConfirmation(route, call, token)
			if err != nil {
				return request, false, fmt.Errorf("confirmation token is invalid, stale, expired, or belongs to another turn")
			}
			request.DocumentID = payload.DocumentID
			request.Arguments = payload.Arguments
			request.ExpectedBefore = append(json.RawMessage(nil), payload.Before...)
			request.Apply = true
			return request, false, nil
		default:
			return request, false, fmt.Errorf("document action mode is invalid")
		}
	}
	if call.Tool == toolcatalog.FeishuToolDocExportGet {
		ticket, ok := rawString(raw["export_ticket"])
		if !ok {
			return request, false, fmt.Errorf("export ticket is invalid")
		}
		internalTicket, err := s.openS13ExportTicket(route, call, ticket)
		if err != nil {
			return request, false, fmt.Errorf("export ticket is invalid, tampered, or belongs to another route")
		}
		raw["export_ticket"] = mustMarshalRaw(internalTicket)
		request.Arguments = mustMarshalRaw(raw)
	}
	if call.Tool != toolcatalog.FeishuToolDocExportGet {
		reference, ok := rawString(raw["document_url"])
		if !ok {
			return request, false, fmt.Errorf("document URL is required")
		}
		documentID, ok := documentIDFromReference(reference)
		if !ok {
			return request, false, fmt.Errorf("document URL is not a valid Feishu docx reference")
		}
		request.DocumentID = documentID
	}
	if call.Tool == toolcatalog.FeishuToolDocMediaInsert || call.Tool == toolcatalog.FeishuToolDocMediaReplace {
		path, ok := rawString(raw["file_path"])
		if !ok || !strings.HasPrefix(path, "/") {
			return request, false, fmt.Errorf("media file path must be absolute")
		}
		displayName, _ := rawString(raw["display_name"])
		max := s.MaxFileBytes
		if max <= 0 {
			max = 100_000_000
		}
		file, name, size, err := OpenOrdinaryFile(path, displayName, max)
		if err != nil {
			return request, false, fmt.Errorf("media is not an allowed ordinary local file")
		}
		request.File, request.FileName, request.FileSize = file, name, size
	}
	if call.Tool == toolcatalog.FeishuToolDocContentInsert {
		if err := s.inlineS13Markdown(route, raw, &request); err != nil {
			return request, false, err
		}
	}
	return request, request.Preview, nil
}

func (s Service) secureS13ExportTicket(route Route, call toolcatalog.ToolCall, response json.RawMessage) (json.RawMessage, error) {
	if s.Protector == nil {
		return nil, fmt.Errorf("export ticket protector is unavailable")
	}
	var payload map[string]any
	if json.Unmarshal(response, &payload) != nil {
		return nil, fmt.Errorf("export response is invalid")
	}
	var opaqueTicket string
	if call.Tool == toolcatalog.FeishuToolDocExportGet {
		// The API sees its internal task ticket; callers must keep using the
		// original route-bound ticket for every pending or completed response.
		var arguments struct {
			ExportTicket string `json:"export_ticket"`
		}
		if err := json.Unmarshal(call.Arguments, &arguments); err != nil || arguments.ExportTicket == "" {
			return nil, fmt.Errorf("export continuation ticket is missing")
		}
		opaqueTicket = arguments.ExportTicket
	} else {
		internalTicket, ok := payload["export_ticket"].(string)
		if !ok || internalTicket == "" {
			return nil, fmt.Errorf("export ticket is missing")
		}
		ciphertext, version, err := s.Protector.Seal(route.AppID, call.SessionID, "", confirmationBinding(route), toolcatalog.FeishuToolDocExportGet, []byte(internalTicket))
		if err != nil {
			return nil, err
		}
		opaqueTicket = fmt.Sprintf("%d.%s", version, base64.RawURLEncoding.EncodeToString(ciphertext))
	}
	payload["export_ticket"] = opaqueTicket
	if nextAction, ok := payload["next_action"].(map[string]any); ok {
		if arguments, ok := nextAction["arguments"].(map[string]any); ok {
			arguments["export_ticket"] = opaqueTicket
		}
	}
	return mustMarshalRaw(payload), nil
}

func (s Service) openS13ExportTicket(route Route, call toolcatalog.ToolCall, token string) (string, error) {
	if s.Protector == nil {
		return "", fmt.Errorf("export ticket protector is unavailable")
	}
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return "", fmt.Errorf("malformed export ticket")
	}
	var version int
	if _, err := fmt.Sscanf(parts[0], "%d", &version); err != nil || version < 1 {
		return "", fmt.Errorf("malformed export ticket version")
	}
	ciphertext, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", err
	}
	plaintext, err := s.Protector.Open(route.AppID, call.SessionID, "", confirmationBinding(route), toolcatalog.FeishuToolDocExportGet, ciphertext, version)
	if err != nil || len(plaintext) == 0 {
		return "", fmt.Errorf("open export ticket: %w", err)
	}
	return string(plaintext), nil
}

func (s Service) inlineS13Markdown(route Route, raw map[string]json.RawMessage, request *domain.DocumentActionRequest) error {
	var source map[string]json.RawMessage
	if !decodeArguments(raw["source"], &source) {
		return fmt.Errorf("markdown source is invalid")
	}
	ref, hasRef := rawString(source["markdown_ref"])
	if !hasRef {
		return nil
	}
	max := s.MaxMarkdownBytes
	if max <= 0 {
		max = 2_000_000
	}
	markdown, err := ReadMarkdownFile(resolveLocalReference(route.WorkspaceDir, ref), max)
	if err != nil {
		return fmt.Errorf("markdown is not an available local UTF-8 file")
	}
	delete(source, "markdown_ref")
	source["markdown"] = mustMarshalRaw(string(markdown))
	raw["source"] = mustMarshalRaw(source)
	request.Arguments = mustMarshalRaw(raw)
	return nil
}

func (s Service) sealConfirmation(route Route, call toolcatalog.ToolCall, request domain.DocumentActionRequest, before json.RawMessage) (string, error) {
	if s.Protector == nil {
		return "", fmt.Errorf("confirmation protector is unavailable")
	}
	payload, err := json.Marshal(confirmationPayload{Tool: call.Tool, DocumentID: request.DocumentID, Arguments: request.Arguments, Before: before, ExpiresAt: time.Now().Add(confirmationTTL).Unix()})
	if err != nil {
		return "", err
	}
	ciphertext, version, err := s.Protector.Seal(route.AppID, call.SessionID, call.RunID, confirmationBinding(route), call.Tool, payload)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%d.%s", version, base64.RawURLEncoding.EncodeToString(ciphertext)), nil
}

func (s Service) openConfirmation(route Route, call toolcatalog.ToolCall, token string) (confirmationPayload, error) {
	var payload confirmationPayload
	if s.Protector == nil {
		return payload, fmt.Errorf("confirmation protector is unavailable")
	}
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return payload, fmt.Errorf("malformed confirmation token")
	}
	var version int
	if _, err := fmt.Sscanf(parts[0], "%d", &version); err != nil || version < 1 {
		return payload, fmt.Errorf("malformed confirmation version")
	}
	ciphertext, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return payload, err
	}
	plaintext, err := s.Protector.Open(route.AppID, call.SessionID, call.RunID, confirmationBinding(route), call.Tool, ciphertext, version)
	if err != nil {
		return payload, err
	}
	if err := json.Unmarshal(plaintext, &payload); err != nil {
		return payload, err
	}
	if payload.Tool != call.Tool || payload.DocumentID == "" || payload.ExpiresAt < time.Now().Unix() || len(payload.Arguments) == 0 || !json.Valid(payload.Arguments) {
		return payload, fmt.Errorf("confirmation token is stale")
	}
	return payload, nil
}

func confirmationBinding(route Route) string {
	digest := sha256.Sum256([]byte(route.ChannelKey + "|" + route.OwnerOpenID + "|" + route.Reply.Type + "|" + route.Reply.ID))
	return fmt.Sprintf("confirmation:%x", digest)
}

func rawString(raw json.RawMessage) (string, bool) {
	var value string
	if len(raw) == 0 || json.Unmarshal(raw, &value) != nil || value == "" {
		return "", false
	}
	return value, true
}

func mustMarshalRaw(value any) json.RawMessage {
	encoded, _ := json.Marshal(value)
	return encoded
}

func safeActionError(err error) string {
	if errors.Is(err, domain.ErrDocumentRejected) {
		// This marker is attached by our API layer only to fixed local state
		// explanations or sanitized platform codes, never raw SDK bodies.
		return err.Error()
	}
	message := strings.ToLower(err.Error())
	if strings.Contains(message, "code=") || strings.Contains(message, "revision") || strings.Contains(message, "permission") || strings.Contains(message, "conflict") || strings.Contains(message, "invalid") {
		return err.Error()
	}
	return "external Feishu request did not complete"
}
