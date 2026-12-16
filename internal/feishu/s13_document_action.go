package feishu

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"time"

	"github.com/google/uuid"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/toolcatalog"
	larkdocx "github.com/larksuite/oapi-sdk-go/v3/service/docx/v1"
	larkdrive "github.com/larksuite/oapi-sdk-go/v3/service/drive/v1"
)

const s13DocumentActionTimeout = 45 * time.Second

// ExecuteDocumentAction uses the App's existing authenticated API client.
// feishuaction binds the local Session/Run and opens any local media descriptor.
func (s *API) ExecuteDocumentAction(ctx context.Context, request domain.DocumentActionRequest) (json.RawMessage, error) {
	if s == nil || s.config == nil || request.Tool == "" {
		return nil, fmt.Errorf("document action is invalid")
	}
	ctx, cancel := context.WithTimeout(ctx, s13DocumentActionTimeout)
	defer cancel()
	switch request.Tool {
	case toolcatalog.FeishuToolDocInfoGet:
		return s.s13DocumentInfo(ctx, request.DocumentID)
	case toolcatalog.FeishuToolDocBlocksList:
		return s.s13DocumentBlocks(ctx, request)
	case toolcatalog.FeishuToolDocBlockGet:
		return s.s13DocumentBlock(ctx, request)
	case toolcatalog.FeishuToolDocBlockTextReplace:
		return s.s13ReplaceBlockText(ctx, request)
	case toolcatalog.FeishuToolDocPublicAccessSet:
		return s.s13PublicAccessSet(ctx, request)
	case toolcatalog.FeishuToolDocMediaInsert, toolcatalog.FeishuToolDocMediaReplace:
		return s.s13Media(ctx, request)
	case toolcatalog.FeishuToolDocContentInsert:
		return s.s13ContentInsert(ctx, request)
	case toolcatalog.FeishuToolDocBlockStyleUpdate, toolcatalog.FeishuToolDocTableUpdate, toolcatalog.FeishuToolDocGridUpdate, toolcatalog.FeishuToolDocTaskUpdate:
		return s.s13StructuredBlockUpdate(ctx, request)
	case toolcatalog.FeishuToolDocBlocksDelete:
		return s.s13BlocksDelete(ctx, request)
	case toolcatalog.FeishuToolDocCommentsList, toolcatalog.FeishuToolDocCommentCreate, toolcatalog.FeishuToolDocCommentReply, toolcatalog.FeishuToolDocCommentResolve:
		return s.s13CommentAction(ctx, request)
	case toolcatalog.FeishuToolDocPermissionsGet, toolcatalog.FeishuToolDocCollaboratorsList, toolcatalog.FeishuToolDocCollaboratorAdd, toolcatalog.FeishuToolDocCollaboratorUpdate, toolcatalog.FeishuToolDocCollaboratorRemove:
		return s.s13PermissionAction(ctx, request)
	case toolcatalog.FeishuToolDocExportStart, toolcatalog.FeishuToolDocExportGet:
		return s.s13ExportAction(ctx, request)
	default:
		return nil, fmt.Errorf("document action is not implemented")
	}
}

func s13SupportedDocumentTools() []string {
	return []string{
		toolcatalog.FeishuToolDocInfoGet,
		toolcatalog.FeishuToolDocBlocksList,
		toolcatalog.FeishuToolDocBlockGet,
		toolcatalog.FeishuToolDocContentInsert,
		toolcatalog.FeishuToolDocBlockTextReplace,
		toolcatalog.FeishuToolDocBlockStyleUpdate,
		toolcatalog.FeishuToolDocTableUpdate,
		toolcatalog.FeishuToolDocGridUpdate,
		toolcatalog.FeishuToolDocTaskUpdate,
		toolcatalog.FeishuToolDocBlocksDelete,
		toolcatalog.FeishuToolDocMediaInsert,
		toolcatalog.FeishuToolDocMediaReplace,
		toolcatalog.FeishuToolDocCommentsList,
		toolcatalog.FeishuToolDocCommentCreate,
		toolcatalog.FeishuToolDocCommentReply,
		toolcatalog.FeishuToolDocCommentResolve,
		toolcatalog.FeishuToolDocPermissionsGet,
		toolcatalog.FeishuToolDocCollaboratorsList,
		toolcatalog.FeishuToolDocCollaboratorAdd,
		toolcatalog.FeishuToolDocCollaboratorUpdate,
		toolcatalog.FeishuToolDocCollaboratorRemove,
		toolcatalog.FeishuToolDocPublicAccessSet,
		toolcatalog.FeishuToolDocExportStart,
		toolcatalog.FeishuToolDocExportGet,
	}
}

func (s *API) s13DocumentInfo(ctx context.Context, documentID string) (json.RawMessage, error) {
	if documentID == "" {
		return nil, fmt.Errorf("document id is invalid")
	}
	startedAt := time.Now()
	response, err := s.docx.Document.Get(ctx, larkdocx.NewGetDocumentReqBuilder().DocumentId(documentID).Build())
	if response != nil {
		s.logFeishuAPICall("docx.document.get", startedAt, &response.CodeError, err)
	} else {
		s.logFeishuAPICall("docx.document.get", startedAt, nil, err)
	}
	if err != nil {
		return nil, fmt.Errorf("get document: %w", err)
	}
	if response == nil || !response.Success() || response.Data == nil || response.Data.Document == nil || response.Data.Document.RevisionId == nil {
		return nil, s13ResponseError("get document", response)
	}
	canonicalURL, urlErr := s.canonicalDocumentURL(ctx, documentID)
	resolution := "resolved"
	if urlErr != nil {
		resolution = "failed"
	}
	return s13JSON(map[string]any{"document": response.Data.Document, "canonical_url": canonicalURL, "url_resolution_outcome": resolution})
}

type s13BlockReadArguments struct {
	DocumentURL string `json:"document_url"`
	BlockID     string `json:"block_id,omitempty"`
	PageToken   string `json:"page_token,omitempty"`
	PageSize    int    `json:"page_size,omitempty"`
	AtRevision  *int   `json:"at_revision_id,omitempty"`
}

func (s *API) s13DocumentBlocks(ctx context.Context, request domain.DocumentActionRequest) (json.RawMessage, error) {
	var arguments s13BlockReadArguments
	if err := json.Unmarshal(request.Arguments, &arguments); err != nil || arguments.DocumentURL == "" {
		return nil, fmt.Errorf("block list parameters are invalid; at_revision_id and page_size must be JSON integers when supplied: %w", domain.ErrDocumentRejected)
	}
	revision := 0
	if arguments.AtRevision != nil {
		revision = *arguments.AtRevision
	} else {
		var err error
		revision, err = s.s13CurrentRevision(ctx, request.DocumentID)
		if err != nil {
			return nil, err
		}
	}
	pageSize := arguments.PageSize
	if pageSize == 0 {
		pageSize = 50
	}
	if pageSize < 1 || pageSize > 100 || revision < 0 {
		return nil, fmt.Errorf("block list parameters are invalid")
	}
	builder := larkdocx.NewListDocumentBlockReqBuilder().DocumentId(request.DocumentID).DocumentRevisionId(revision).PageSize(pageSize)
	if arguments.PageToken != "" {
		builder.PageToken(arguments.PageToken)
	}
	startedAt := time.Now()
	response, err := s.docx.DocumentBlock.List(ctx, builder.Build())
	if response != nil {
		s.logFeishuAPICall("docx.document_block.list", startedAt, &response.CodeError, err)
	} else {
		s.logFeishuAPICall("docx.document_block.list", startedAt, nil, err)
	}
	if err != nil {
		return nil, fmt.Errorf("list document blocks: %w", err)
	}
	if response == nil || !response.Success() || response.Data == nil {
		return nil, s13ResponseError("list document blocks", response)
	}
	result := map[string]any{"blocks": response.Data.Items, "revision_id": revision}
	if response.Data.HasMore != nil && *response.Data.HasMore && response.Data.PageToken != nil && *response.Data.PageToken != "" {
		result["next_action"] = map[string]any{"tool": toolcatalog.FeishuToolDocBlocksList, "arguments": map[string]any{"document_url": arguments.DocumentURL, "page_token": *response.Data.PageToken, "at_revision_id": revision, "page_size": pageSize}}
	}
	return s13JSON(result)
}

func (s *API) s13DocumentBlock(ctx context.Context, request domain.DocumentActionRequest) (json.RawMessage, error) {
	var arguments s13BlockReadArguments
	if err := json.Unmarshal(request.Arguments, &arguments); err != nil || arguments.BlockID == "" || arguments.AtRevision == nil || *arguments.AtRevision < 0 {
		return nil, fmt.Errorf("block get parameters are invalid")
	}
	startedAt := time.Now()
	response, err := s.docx.DocumentBlock.Get(ctx, larkdocx.NewGetDocumentBlockReqBuilder().DocumentId(request.DocumentID).BlockId(arguments.BlockID).DocumentRevisionId(*arguments.AtRevision).Build())
	if response != nil {
		s.logFeishuAPICall("docx.document_block.get", startedAt, &response.CodeError, err)
	} else {
		s.logFeishuAPICall("docx.document_block.get", startedAt, nil, err)
	}
	if err != nil {
		return nil, fmt.Errorf("get document block: %w", err)
	}
	if response == nil || !response.Success() || response.Data == nil || response.Data.Block == nil {
		return nil, s13ResponseError("get document block", response)
	}
	return s13JSON(map[string]any{"block": response.Data.Block, "revision_id": *arguments.AtRevision})
}

func (s *API) s13CurrentRevision(ctx context.Context, documentID string) (int, error) {
	response, err := s.docx.Document.Get(ctx, larkdocx.NewGetDocumentReqBuilder().DocumentId(documentID).Build())
	if err != nil {
		return 0, fmt.Errorf("get document revision: %w", err)
	}
	if response == nil || !response.Success() || response.Data == nil || response.Data.Document == nil || response.Data.Document.RevisionId == nil {
		return 0, s13ResponseError("get document revision", response)
	}
	return *response.Data.Document.RevisionId, nil
}

type s13TextReplaceArguments struct {
	BlockID          string `json:"block_id"`
	ExpectedRevision int    `json:"expected_revision_id"`
	Text             string `json:"text"`
}

func (s *API) s13ReplaceBlockText(ctx context.Context, request domain.DocumentActionRequest) (json.RawMessage, error) {
	var arguments s13TextReplaceArguments
	if err := json.Unmarshal(request.Arguments, &arguments); err != nil || arguments.BlockID == "" || arguments.ExpectedRevision < 0 {
		return nil, fmt.Errorf("text replacement parameters are invalid")
	}
	if err := s.s13RequireRevision(ctx, request.DocumentID, arguments.ExpectedRevision); err != nil {
		return nil, err
	}
	element := larkdocx.NewTextElementBuilder().TextRun(larkdocx.NewTextRunBuilder().Content(arguments.Text).Build()).Build()
	update := larkdocx.NewUpdateBlockRequestBuilder().UpdateTextElements(larkdocx.NewUpdateTextElementsRequestBuilder().Elements([]*larkdocx.TextElement{element}).Build()).Build()
	clientToken := s13ClientToken("s13-text-", request.Arguments)
	apiRequest := larkdocx.NewPatchDocumentBlockReqBuilder().DocumentId(request.DocumentID).BlockId(arguments.BlockID).DocumentRevisionId(arguments.ExpectedRevision).ClientToken(clientToken).UpdateBlockRequest(update).Build()
	startedAt := time.Now()
	response, err := s.docx.DocumentBlock.Patch(ctx, apiRequest)
	if response != nil {
		s.logFeishuAPICall("docx.document_block.patch_text", startedAt, &response.CodeError, err)
	} else {
		s.logFeishuAPICall("docx.document_block.patch_text", startedAt, nil, err)
	}
	if err != nil {
		return nil, fmt.Errorf("replace block text: %w", err)
	}
	if response == nil || !response.Success() || response.Data == nil || response.Data.Block == nil || response.Data.DocumentRevisionId == nil {
		return nil, s13ResponseError("replace block text", response)
	}
	return s13JSON(map[string]any{"block": response.Data.Block, "revision_id": *response.Data.DocumentRevisionId})
}

func (s *API) s13RequireRevision(ctx context.Context, documentID string, expected int) error {
	current, err := s.s13CurrentRevision(ctx, documentID)
	if err != nil {
		return err
	}
	if current != expected {
		return fmt.Errorf("revision conflict: expected=%d current=%d", expected, current)
	}
	return nil
}

type s13PublicAccessArguments struct {
	AccessMode string `json:"access_mode"`
}

func (s *API) s13PublicAccessSet(ctx context.Context, request domain.DocumentActionRequest) (json.RawMessage, error) {
	var arguments s13PublicAccessArguments
	if err := json.Unmarshal(request.Arguments, &arguments); err != nil || !validS13AccessMode(arguments.AccessMode) {
		return nil, fmt.Errorf("public access parameters are invalid")
	}
	canShare, err := s.s13PermissionAuth(ctx, request.DocumentID, larkdrive.PermShare)
	if err != nil {
		return nil, err
	}
	if !canShare {
		return nil, fmt.Errorf("share permission is required before changing public access")
	}
	before, err := s.s13PublicAccess(ctx, request.DocumentID)
	if err != nil {
		return nil, err
	}
	if request.Apply {
		if err := s13VerifyExpectedBefore(request.ExpectedBefore, before); err != nil {
			return nil, err
		}
	}
	afterSummary := map[string]any{"link_share_entity": arguments.AccessMode}
	if arguments.AccessMode == "anyone_readable" || arguments.AccessMode == "anyone_editable" {
		afterSummary["external_access"] = true
	}
	if request.Preview {
		return s13JSON(map[string]any{"before": before, "after": afterSummary, "risk": "link access will change; apply only after the user's explicit request"})
	}
	if !request.Apply {
		return nil, fmt.Errorf("public access change requires preview and apply")
	}
	builder := larkdrive.NewPermissionPublicRequestBuilder().LinkShareEntity(arguments.AccessMode)
	if arguments.AccessMode == "anyone_readable" || arguments.AccessMode == "anyone_editable" {
		builder.ExternalAccess(true)
	}
	startedAt := time.Now()
	response, err := s.drive.PermissionPublic.Patch(ctx, larkdrive.NewPatchPermissionPublicReqBuilder().Token(request.DocumentID).Type(larkdrive.TokenTypeGetPermissionPublicDocx).PermissionPublicRequest(builder.Build()).Build())
	if response != nil {
		s.logFeishuAPICall("drive.permission_public.patch", startedAt, &response.CodeError, err)
	} else {
		s.logFeishuAPICall("drive.permission_public.patch", startedAt, nil, err)
	}
	if err != nil {
		return nil, fmt.Errorf("set public access: %w", err)
	}
	if response == nil || !response.Success() {
		return nil, s13ResponseError("set public access", response)
	}
	after, err := s.s13PublicAccess(ctx, request.DocumentID)
	if err != nil {
		return nil, fmt.Errorf("read back public access: %w", err)
	}
	if after.LinkShareEntity == nil || *after.LinkShareEntity != arguments.AccessMode {
		return nil, fmt.Errorf("public access read-back mismatch")
	}
	if (arguments.AccessMode == "anyone_readable" || arguments.AccessMode == "anyone_editable") && (after.ExternalAccess == nil || !*after.ExternalAccess) {
		return nil, fmt.Errorf("public access external read-back mismatch")
	}
	return s13JSON(map[string]any{"before": before, "after": after, "read_back": true})
}

func s13VerifyExpectedBefore(expectedPreview json.RawMessage, current any) error {
	var preview struct {
		Before json.RawMessage `json:"before"`
	}
	if len(expectedPreview) == 0 || json.Unmarshal(expectedPreview, &preview) != nil || len(preview.Before) == 0 {
		return fmt.Errorf("authenticated preview before state is required")
	}
	var expectedValue, currentValue any
	currentJSON, err := json.Marshal(current)
	if err != nil || json.Unmarshal(preview.Before, &expectedValue) != nil || json.Unmarshal(currentJSON, &currentValue) != nil {
		return fmt.Errorf("preview before state is invalid")
	}
	if !reflect.DeepEqual(expectedValue, currentValue) {
		return fmt.Errorf("document state changed since preview")
	}
	return nil
}

func (s *API) s13PublicAccess(ctx context.Context, documentID string) (*larkdrive.PermissionPublic, error) {
	startedAt := time.Now()
	response, err := s.drive.PermissionPublic.Get(ctx, larkdrive.NewGetPermissionPublicReqBuilder().Token(documentID).Type(larkdrive.TokenTypeGetPermissionPublicDocx).Build())
	if response != nil {
		s.logFeishuAPICall("drive.permission_public.get", startedAt, &response.CodeError, err)
	} else {
		s.logFeishuAPICall("drive.permission_public.get", startedAt, nil, err)
	}
	if err != nil {
		return nil, fmt.Errorf("get public access: %w", err)
	}
	if response == nil || !response.Success() || response.Data == nil || response.Data.PermissionPublic == nil {
		return nil, s13ResponseError("get public access", response)
	}
	return response.Data.PermissionPublic, nil
}

func validS13AccessMode(mode string) bool {
	switch mode {
	case larkdrive.LinkShareEntityClosed, larkdrive.LinkShareEntityTenantReadable, larkdrive.LinkShareEntityTenantEditable, larkdrive.LinkShareEntityAnyoneReadable, larkdrive.LinkShareEntityAnyoneEditable:
		return true
	default:
		return false
	}
}

type s13Placement struct {
	Where         string `json:"where"`
	ParentBlockID string `json:"parent_block_id,omitempty"`
	AnchorBlockID string `json:"anchor_block_id,omitempty"`
	Index         int    `json:"index,omitempty"`
}

type s13MediaArguments struct {
	BlockID          string       `json:"block_id,omitempty"`
	ExpectedRevision int          `json:"expected_revision_id"`
	Placement        s13Placement `json:"placement,omitempty"`
	Kind             string       `json:"kind"`
	Caption          string       `json:"caption,omitempty"`
	Align            string       `json:"align,omitempty"`
	Scale            float64      `json:"scale,omitempty"`
	DisplayName      string       `json:"display_name,omitempty"`
	ViewType         string       `json:"view_type,omitempty"`
}

func (s *API) s13Media(ctx context.Context, request domain.DocumentActionRequest) (json.RawMessage, error) {
	var arguments s13MediaArguments
	if err := json.Unmarshal(request.Arguments, &arguments); err != nil || request.File == nil || request.FileName == "" || request.FileSize <= 0 || (arguments.Kind != "image" && arguments.Kind != "file") || arguments.ExpectedRevision < 0 {
		return nil, fmt.Errorf("media parameters are invalid; expected_revision_id must be a JSON integer, placement must be a JSON object and scale must be a JSON number when supplied: %w", domain.ErrDocumentRejected)
	}
	if arguments.Kind == "image" {
		if arguments.DisplayName != "" || arguments.ViewType != "" || arguments.Align != "" && map[string]int{"left": 1, "center": 2, "right": 3}[arguments.Align] == 0 || arguments.Scale < 0 || arguments.Scale > 10 {
			return nil, fmt.Errorf("image display parameters are invalid")
		}
	} else if arguments.Caption != "" || arguments.Align != "" || arguments.Scale != 0 || arguments.ViewType != "" || request.Tool == toolcatalog.FeishuToolDocMediaReplace && arguments.DisplayName != "" {
		return nil, fmt.Errorf("file display parameters are invalid")
	}
	if err := s.s13RequireRevision(ctx, request.DocumentID, arguments.ExpectedRevision); err != nil {
		return nil, err
	}
	if arguments.Kind == "image" {
		header := make([]byte, 16)
		count, _ := request.File.ReadAt(header, 0)
		if !isSupportedImageSignature(header[:count]) {
			return nil, fmt.Errorf("image signature is invalid")
		}
	}
	blockID := arguments.BlockID
	revision := arguments.ExpectedRevision
	if request.Tool == toolcatalog.FeishuToolDocMediaInsert {
		parentID, index, err := s.s13ResolvePlacement(ctx, request.DocumentID, revision, arguments.Placement)
		if err != nil {
			return nil, err
		}
		name := request.FileName
		if arguments.DisplayName != "" {
			name = arguments.DisplayName
		}
		block := s13EmptyMediaBlock(arguments.Kind, name, arguments.ViewType)
		body := larkdocx.NewCreateDocumentBlockChildrenReqBodyBuilder().Children([]*larkdocx.Block{block}).Index(index).Build()
		clientToken := s13ClientToken("s13-media-block-", request.Arguments)
		startedAt := time.Now()
		response, err := s.docx.DocumentBlockChildren.Create(ctx, larkdocx.NewCreateDocumentBlockChildrenReqBuilder().DocumentId(request.DocumentID).BlockId(parentID).DocumentRevisionId(revision).ClientToken(clientToken).Body(body).Build())
		if response != nil {
			s.logFeishuAPICall("docx.document_block_children.create_media", startedAt, &response.CodeError, err)
		} else {
			s.logFeishuAPICall("docx.document_block_children.create_media", startedAt, nil, err)
		}
		if err != nil {
			return nil, fmt.Errorf("create media block: %w", err)
		}
		if response == nil || !response.Success() || response.Data == nil || len(response.Data.Children) != 1 || response.Data.Children[0] == nil || response.Data.DocumentRevisionId == nil {
			return nil, s13ResponseError("create media block", response)
		}
		blockID, err = s13CreatedMediaBlockID(arguments.Kind, response.Data.Children[0])
		if err != nil {
			return nil, err
		}
		revision = *response.Data.DocumentRevisionId
	} else {
		if blockID == "" {
			return nil, fmt.Errorf("media block id is invalid")
		}
		block, err := s.s13GetBlock(ctx, request.DocumentID, blockID, revision)
		if err != nil {
			return nil, err
		}
		if (arguments.Kind == "image" && block.Image == nil) || (arguments.Kind == "file" && block.File == nil) {
			return nil, fmt.Errorf("media kind does not match block")
		}
	}
	uploadRequest := request
	if request.Tool == toolcatalog.FeishuToolDocMediaInsert && arguments.DisplayName != "" {
		uploadRequest.FileName = arguments.DisplayName
	}
	mediaToken, uploadStage, err := s.s13UploadMedia(ctx, uploadRequest, arguments.Kind, blockID)
	if err != nil {
		return nil, err
	}
	update := larkdocx.NewUpdateBlockRequestBuilder()
	if arguments.Kind == "image" {
		replace := larkdocx.NewReplaceImageRequestBuilder().Token(mediaToken)
		if arguments.Align != "" {
			align := map[string]int{"left": 1, "center": 2, "right": 3}[arguments.Align]
			if align == 0 {
				return nil, fmt.Errorf("image alignment is invalid")
			}
			replace.Align(align)
		}
		if arguments.Caption != "" {
			replace.Caption(larkdocx.NewCaptionBuilder().Content(arguments.Caption).Build())
		}
		if arguments.Scale > 0 {
			replace.Scale(arguments.Scale)
		}
		update.ReplaceImage(replace.Build())
	} else {
		update.ReplaceFile(larkdocx.NewReplaceFileRequestBuilder().Token(mediaToken).Build())
	}
	patchToken := s13ClientToken("s13-media-patch-", append(request.Arguments, []byte(mediaToken)...))
	startedAt := time.Now()
	patch, err := s.docx.DocumentBlock.Patch(ctx, larkdocx.NewPatchDocumentBlockReqBuilder().DocumentId(request.DocumentID).BlockId(blockID).DocumentRevisionId(revision).ClientToken(patchToken).UpdateBlockRequest(update.Build()).Build())
	if patch != nil {
		s.logFeishuAPICall("docx.document_block.patch_media", startedAt, &patch.CodeError, err)
	} else {
		s.logFeishuAPICall("docx.document_block.patch_media", startedAt, nil, err)
	}
	if err != nil {
		return nil, fmt.Errorf("replace media token: %w", err)
	}
	if patch == nil || !patch.Success() || patch.Data == nil || patch.Data.DocumentRevisionId == nil {
		return nil, s13ResponseError("replace media token", patch)
	}
	revision = *patch.Data.DocumentRevisionId
	readBack, err := s.s13GetBlock(ctx, request.DocumentID, blockID, revision)
	if err != nil {
		return nil, fmt.Errorf("read back media block: %w", err)
	}
	if !s13BlockHasMediaToken(readBack, arguments.Kind, mediaToken) {
		return nil, fmt.Errorf("media read-back mismatch")
	}
	return s13JSON(map[string]any{"stage": "read_back", "upload_stage": uploadStage, "media_block_id": blockID, "media_token": mediaToken, "revision_id": revision, "block": readBack})
}

func s13EmptyMediaBlock(kind, name, viewType string) *larkdocx.Block {
	if kind == "image" {
		return larkdocx.NewBlockBuilder().BlockType(27).Image(larkdocx.NewImageBuilder().Build()).Build()
	}
	// Feishu's two-step attachment flow requires an empty file block first.
	// The display name is supplied by the subsequent media upload; including
	// name or view_type on the empty block makes the create call reject it.
	_ = name
	_ = viewType
	return larkdocx.NewBlockBuilder().BlockType(23).File(larkdocx.NewFileBuilder().Build()).Build()
}

func s13CreatedMediaBlockID(kind string, created *larkdocx.Block) (string, error) {
	if created == nil {
		return "", fmt.Errorf("created media block is unavailable")
	}
	// Feishu wraps a newly created File block in a generated View block. Media
	// upload and replace_file must target its single inner File child.
	if kind == "file" && created.BlockType != nil && *created.BlockType == 33 {
		if len(created.Children) != 1 || created.Children[0] == "" {
			return "", fmt.Errorf("created file block wrapper has no inner file block")
		}
		return created.Children[0], nil
	}
	if created.BlockId == nil || *created.BlockId == "" {
		return "", fmt.Errorf("created media block ID is unavailable")
	}
	return *created.BlockId, nil
}

func (s *API) s13ResolvePlacement(ctx context.Context, documentID string, revision int, placement s13Placement) (string, int, error) {
	switch placement.Where {
	case "start":
		if placement.ParentBlockID != "" {
			return placement.ParentBlockID, 0, nil
		}
	case "end":
		if placement.ParentBlockID != "" {
			return placement.ParentBlockID, -1, nil
		}
	case "at_index":
		if placement.ParentBlockID != "" && placement.Index >= 0 {
			return placement.ParentBlockID, placement.Index, nil
		}
	case "before", "after":
		if placement.AnchorBlockID == "" {
			break
		}
		anchor, err := s.s13GetBlock(ctx, documentID, placement.AnchorBlockID, revision)
		if err != nil {
			return "", 0, err
		}
		if anchor.ParentId == nil || *anchor.ParentId == "" {
			return "", 0, fmt.Errorf("anchor parent is unavailable")
		}
		parent, err := s.s13GetBlock(ctx, documentID, *anchor.ParentId, revision)
		if err != nil {
			return "", 0, err
		}
		for index, childID := range parent.Children {
			if childID == placement.AnchorBlockID {
				if placement.Where == "after" {
					index++
				}
				return *anchor.ParentId, index, nil
			}
		}
		return "", 0, fmt.Errorf("anchor is absent from parent")
	}
	return "", 0, fmt.Errorf("media placement is invalid")
}

func (s *API) s13UploadMedia(ctx context.Context, request domain.DocumentActionRequest, kind, blockID string) (string, string, error) {
	if request.FileSize > 20*1024*1024 {
		return s.s13UploadMediaShards(ctx, request, kind, blockID)
	}
	if _, err := request.File.Seek(0, 0); err != nil {
		return "", "", fmt.Errorf("seek media: %w", err)
	}
	parentType := larkdrive.ParentTypeUploadAllMediaDocxImage
	if kind == "file" {
		parentType = larkdrive.ParentTypeUploadAllMediaDocxFile
	}
	body := larkdrive.NewUploadAllMediaReqBodyBuilder().FileName(request.FileName).ParentType(parentType).ParentNode(blockID).Size(int(request.FileSize)).File(request.File).Build()
	response, err := s.drive.Media.UploadAll(ctx, larkdrive.NewUploadAllMediaReqBuilder().Body(body).Build())
	if err != nil {
		return "", "upload_all", fmt.Errorf("upload media: %w", err)
	}
	if response == nil || !response.Success() || response.Data == nil || response.Data.FileToken == nil || *response.Data.FileToken == "" {
		return "", "upload_all", s13ResponseError("upload media", response)
	}
	return *response.Data.FileToken, "upload_all", nil
}

func (s *API) s13UploadMediaShards(ctx context.Context, request domain.DocumentActionRequest, kind, blockID string) (string, string, error) {
	parentType := larkdrive.ParentTypeUploadPrepareMediaDocxImage
	if kind == "file" {
		parentType = larkdrive.ParentTypeUploadPrepareMediaDocxFile
	}
	info := larkdrive.NewMediaUploadInfoBuilder().FileName(request.FileName).ParentType(parentType).ParentNode(blockID).Size(int(request.FileSize)).Build()
	prepared, err := s.drive.Media.UploadPrepare(ctx, larkdrive.NewUploadPrepareMediaReqBuilder().MediaUploadInfo(info).Build())
	if err != nil {
		return "", "upload_prepare", fmt.Errorf("prepare media upload: %w", err)
	}
	if prepared == nil || !prepared.Success() || prepared.Data == nil || prepared.Data.UploadId == nil || prepared.Data.BlockSize == nil || prepared.Data.BlockNum == nil || *prepared.Data.BlockSize <= 0 || *prepared.Data.BlockNum <= 0 {
		return "", "upload_prepare", s13ResponseError("prepare media upload", prepared)
	}
	uploadID, blockSize, blockNum := *prepared.Data.UploadId, int64(*prepared.Data.BlockSize), *prepared.Data.BlockNum
	for sequence := 0; sequence < blockNum; sequence++ {
		offset := int64(sequence) * blockSize
		size := blockSize
		if remaining := request.FileSize - offset; remaining < size {
			size = remaining
		}
		if size <= 0 {
			return "", "upload_part", fmt.Errorf("media shard plan is invalid")
		}
		body := larkdrive.NewUploadPartMediaReqBodyBuilder().UploadId(uploadID).Seq(sequence).Size(int(size)).File(io.NewSectionReader(request.File, offset, size)).Build()
		part, err := s.drive.Media.UploadPart(ctx, larkdrive.NewUploadPartMediaReqBuilder().Body(body).Build())
		if err != nil {
			return "", "upload_part", fmt.Errorf("upload media shard %d: %w", sequence, err)
		}
		if part == nil || !part.Success() {
			return "", "upload_part", s13ResponseError("upload media shard", part)
		}
	}
	finishBody := larkdrive.NewUploadFinishMediaReqBodyBuilder().UploadId(uploadID).BlockNum(blockNum).Build()
	finished, err := s.drive.Media.UploadFinish(ctx, larkdrive.NewUploadFinishMediaReqBuilder().Body(finishBody).Build())
	if err != nil {
		return "", "upload_finish", fmt.Errorf("finish media upload: %w", err)
	}
	if finished == nil || !finished.Success() || finished.Data == nil || finished.Data.FileToken == nil || *finished.Data.FileToken == "" {
		return "", "upload_finish", s13ResponseError("finish media upload", finished)
	}
	return *finished.Data.FileToken, "upload_finish", nil
}

func (s *API) s13GetBlock(ctx context.Context, documentID, blockID string, revision int) (*larkdocx.Block, error) {
	response, err := s.docx.DocumentBlock.Get(ctx, larkdocx.NewGetDocumentBlockReqBuilder().DocumentId(documentID).BlockId(blockID).DocumentRevisionId(revision).Build())
	if err != nil {
		return nil, fmt.Errorf("get document block: %w", err)
	}
	if response == nil || !response.Success() || response.Data == nil || response.Data.Block == nil {
		return nil, s13ResponseError("get document block", response)
	}
	return response.Data.Block, nil
}

func s13BlockHasMediaToken(block *larkdocx.Block, kind, token string) bool {
	if block == nil {
		return false
	}
	if kind == "image" {
		return block.Image != nil && block.Image.Token != nil && *block.Image.Token == token
	}
	return block.File != nil && block.File.Token != nil && *block.File.Token == token
}

func isSupportedImageSignature(header []byte) bool { return hasFeishuImageSignature(header) }

func s13ClientToken(prefix string, payload []byte) string {
	digest := sha256.Sum256(append([]byte(prefix+"|"), payload...))
	var token uuid.UUID
	copy(token[:], digest[:16])
	token[6] = (token[6] & 0x0f) | 0x40
	token[8] = (token[8] & 0x3f) | 0x80
	return token.String()
}

func s13JSON(value any) (json.RawMessage, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("encode document result: %w", err)
	}
	return encoded, nil
}

func s13ResponseError(operation string, response interface{ Success() bool }) error {
	if response == nil {
		return fmt.Errorf("%s: empty response", operation)
	}
	return fmt.Errorf("%s: rejected", operation)
}
