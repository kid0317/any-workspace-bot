package feishu

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/output"
	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
	larkdocx "github.com/larksuite/oapi-sdk-go/v3/service/docx/v1"
	larkdrive "github.com/larksuite/oapi-sdk-go/v3/service/drive/v1"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
	"io"
	"log/slog"
	"net/url"
	"os"
	"strings"
	"time"
)

const (
	maxDocumentDescendantBlocks  = 1000
	maxFeishuMessageImageBytes   = 10_000_000
	documentOperationTimeout     = 20 * time.Second
	documentCreateTimeout        = 120 * time.Second
	documentOwnerTransferTimeout = 5 * time.Second
	documentAnnouncementTimeout  = 15 * time.Second
)

func (s *API) logFeishuAPICall(operation string, startedAt time.Time, response *larkcore.CodeError, transportErr error) {
	code := 0
	outcome := "succeeded"
	if response != nil {
		code = response.Code
	}
	if transportErr != nil {
		outcome = "transport_failed"
	} else if code != 0 {
		outcome = "rejected"
	}
	slog.Info("feishu_api_call", "operation", operation, "outcome", outcome, "code", code, "duration_ms", time.Since(startedAt).Milliseconds())
}
func (s *API) SendCurrentText(ctx context.Context, target domain.ReplyTarget, text string) (string, error) {
	if target.Type != "chat_id" {
		return "", fmt.Errorf("current channel target is invalid")
	}
	return s.SendText(ctx, target.ID, text)
}

// UploadAndSend uses the same opened file descriptor validated by the action
// layer, uploads it once, then sends it only to the already-bound reply target.
func (s *API) UploadAndSend(ctx context.Context, target domain.ReplyTarget, file *os.File, fileName string) (string, string, error) {
	if file == nil || fileName == "" || target.ID == "" || target.Type != "chat_id" {
		return "", "", fmt.Errorf("file send parameters are invalid")
	}
	ctx, cancel := context.WithTimeout(ctx, documentOperationTimeout)
	defer cancel()
	isImage, err := isFeishuMessageImage(file)
	if err != nil {
		return "", "", fmt.Errorf("inspect upload payload: %w", err)
	}
	if isImage {
		return s.uploadImageAndSend(ctx, target, file)
	}
	fileType := "stream"
	startedAt := time.Now()
	upload, err := s.im.File.Create(ctx, larkim.NewCreateFileReqBuilder().Body(&larkim.CreateFileReqBody{FileType: &fileType, FileName: &fileName, File: file}).Build())
	if upload != nil {
		s.logFeishuAPICall("im.file.create", startedAt, &upload.CodeError, err)
	} else {
		s.logFeishuAPICall("im.file.create", startedAt, nil, err)
	}
	if err != nil {
		return "", "", fmt.Errorf("upload feishu file: %w", err)
	}
	if !upload.Success() || upload.Data == nil || upload.Data.FileKey == nil {
		return "", "", fmt.Errorf("upload feishu file: code=%d", upload.Code)
	}
	content, err := json.Marshal(map[string]string{"file_key": *upload.Data.FileKey})
	if err != nil {
		return "", "", fmt.Errorf("marshal file message: %w", err)
	}
	messageID, err := s.create(ctx, target.ID, larkim.MsgTypeFile, string(content))
	return *upload.Data.FileKey, messageID, err
}

func (s *API) uploadImageAndSend(ctx context.Context, target domain.ReplyTarget, file *os.File) (string, string, error) {
	imageType := larkim.CreateImageImageTypeMessage
	startedAt := time.Now()
	upload, err := s.im.Image.Create(ctx, larkim.NewCreateImageReqBuilder().Body(larkim.NewCreateImageReqBodyBuilder().ImageType(imageType).Image(file).Build()).Build())
	if upload != nil {
		s.logFeishuAPICall("im.image.create", startedAt, &upload.CodeError, err)
	} else {
		s.logFeishuAPICall("im.image.create", startedAt, nil, err)
	}
	if err != nil {
		return "", "", fmt.Errorf("upload feishu image: %w", err)
	}
	if !upload.Success() || upload.Data == nil || upload.Data.ImageKey == nil {
		return "", "", fmt.Errorf("upload feishu image: code=%d", upload.Code)
	}
	content, err := json.Marshal(map[string]string{"image_key": *upload.Data.ImageKey})
	if err != nil {
		return "", "", fmt.Errorf("marshal image message: %w", err)
	}
	messageID, err := s.create(ctx, target.ID, larkim.MsgTypeImage, string(content))
	return *upload.Data.ImageKey, messageID, err
}

// isFeishuMessageImage detects the image formats supported by Feishu's image
// upload API. ReadAt deliberately leaves the already-validated descriptor at
// offset zero for whichever upload path follows.
func isFeishuMessageImage(file *os.File) (bool, error) {
	if file == nil {
		return false, errors.New("file is nil")
	}
	info, err := file.Stat()
	if err != nil {
		return false, err
	}
	if info.Size() > maxFeishuMessageImageBytes {
		return false, nil
	}
	var header [12]byte
	n, readErr := file.ReadAt(header[:], 0)
	if readErr != nil && readErr != io.EOF {
		return false, readErr
	}
	return hasFeishuImageSignature(header[:n]), nil
}

func hasFeishuImageSignature(header []byte) bool {
	if len(header) >= 3 && header[0] == 0xff && header[1] == 0xd8 && header[2] == 0xff { // JPEG
		return true
	}
	if len(header) >= 8 && string(header[:8]) == "\x89PNG\r\n\x1a\n" { // PNG
		return true
	}
	if len(header) >= 6 && (string(header[:6]) == "GIF87a" || string(header[:6]) == "GIF89a") { // GIF
		return true
	}
	if len(header) >= 12 && string(header[:4]) == "RIFF" && string(header[8:12]) == "WEBP" { // WEBP
		return true
	}
	if len(header) >= 4 && (string(header[:4]) == "II*\x00" || string(header[:4]) == "MM\x00*") { // TIFF
		return true
	}
	if len(header) >= 2 && string(header[:2]) == "BM" { // BMP
		return true
	}
	return len(header) >= 4 && header[0] == 0 && header[1] == 0 && header[2] == 1 && header[3] == 0 // ICO
}

// CreateDocumentAndAnnounce creates the current App's document and sends its
// URL to the same trusted reply target. Content conversion is deliberately
// kept in the action boundary; the URL is announced even if later content
// writing reports a partial outcome.
func (s *API) CreateDocumentAndAnnounce(ctx context.Context, target domain.ReplyTarget, ownerOpenID, title string, markdown []byte) (domain.DocumentOutcome, error) {
	if target.ID == "" || target.Type != "chat_id" || ownerOpenID == "" || len(markdown) == 0 {
		return domain.DocumentOutcome{}, fmt.Errorf("document parameters are invalid")
	}
	ctx, cancel := context.WithTimeout(ctx, documentCreateTimeout)
	defer cancel()
	body := larkdocx.NewCreateDocumentReqBodyBuilder().Title(title)

	request := larkdocx.NewCreateDocumentReqBuilder().Body(body.Build()).Build()
	startedAt := time.Now()
	response, err := s.docx.Document.Create(ctx, request)
	if response != nil {
		s.logFeishuAPICall("docx.document.create", startedAt, &response.CodeError, err)
	} else {
		s.logFeishuAPICall("docx.document.create", startedAt, nil, err)
	}
	if err != nil {
		return domain.DocumentOutcome{}, fmt.Errorf("create document: %w", err)
	}
	if !response.Success() || response.Data == nil || response.Data.Document == nil || response.Data.Document.DocumentId == nil {
		return domain.DocumentOutcome{}, fmt.Errorf("create document: code=%d", response.Code)
	}
	documentID := *response.Data.Document.DocumentId
	var retention ownerRetentionResult
	transferOwner := func() (bool, string) {
		// Removing the App's old-owner permission can revoke its ability to
		// finish Docx writes. Transfer only after the content attempt, but
		// before the visible URL announcement, so every created document still
		// gets exactly one immediate best-effort owner transfer.
		transferCtx, cancelTransfer := documentPostCreateContext(ctx, documentOwnerTransferTimeout)
		defer cancelTransfer()
		retention = transferDocumentOwnerRetainingAccess(transferCtx, larkOwnerTransferer{client: s.drive.PermissionMember, logAPICall: s.logFeishuAPICall}, documentID, ownerOpenID)
		return retention.Transferred, retention.Outcome
	}
	finish := func(contentWritten bool) domain.DocumentOutcome {
		transferred, transferOutcome := transferOwner()
		canonicalURL, urlErr := s.canonicalDocumentURL(ctx, documentID)
		if urlErr != nil {
			return decorateDocumentOutcome(domain.DocumentOutcome{DocumentID: documentID, URLResolutionOutcome: "failed", ContentWritten: contentWritten, AnnouncementOutcome: "url_unavailable", OwnerTransferred: transferred, OwnerTransferOutcome: transferOutcome}, retention)
		}
		announcement := "sent"
		if announceErr := s.announceDocumentURL(ctx, target, canonicalURL); announceErr != nil {
			announcement = "failed"
			if errors.Is(announceErr, output.ErrUnknown) {
				announcement = "unknown"
			}
		}
		return decorateDocumentOutcome(domain.DocumentOutcome{DocumentID: documentID, URLResolutionOutcome: "resolved", URL: canonicalURL, ContentWritten: contentWritten, AnnouncementOutcome: announcement, OwnerTransferred: transferred, OwnerTransferOutcome: transferOutcome}, retention)
	}
	startedAt = time.Now()
	converted, convertErr := s.docx.Document.Convert(ctx, larkdocx.NewConvertDocumentReqBuilder().Body(larkdocx.NewConvertDocumentReqBodyBuilder().ContentType(larkdocx.OpenAPIConvertContentToDocXBlocksContentTypeMarkdown).Content(string(markdown)).Build()).Build())
	if converted != nil {
		s.logFeishuAPICall("docx.document.convert", startedAt, &converted.CodeError, convertErr)
	} else {
		s.logFeishuAPICall("docx.document.convert", startedAt, nil, convertErr)
	}
	if convertErr != nil || converted == nil || !converted.Success() || converted.Data == nil || len(converted.Data.FirstLevelBlockIds) == 0 || len(converted.Data.Blocks) == 0 {
		return finish(false), nil
	}
	sanitizeConvertedBlocks(converted.Data.Blocks)
	batches, batchErr := planDocumentBlockDescendantBatches(converted.Data.FirstLevelBlockIds, converted.Data.Blocks, maxDocumentDescendantBlocks)
	if batchErr != nil {
		return finish(false), nil
	}
	for _, batch := range batches {
		write := larkdocx.NewCreateDocumentBlockDescendantReqBuilder().DocumentId(*response.Data.Document.DocumentId).BlockId(*response.Data.Document.DocumentId).DocumentRevisionId(-1).Body(larkdocx.NewCreateDocumentBlockDescendantReqBodyBuilder().ChildrenId(batch.ChildrenID).Descendants(batch.Descendants).Index(-1).Build()).Build()
		startedAt = time.Now()
		writeResponse, writeErr := s.docx.DocumentBlockDescendant.Create(ctx, write)
		if writeResponse != nil {
			s.logFeishuAPICall("docx.document_block_descendant.create", startedAt, &writeResponse.CodeError, writeErr)
		} else {
			s.logFeishuAPICall("docx.document_block_descendant.create", startedAt, nil, writeErr)
		}
		if writeErr != nil || writeResponse == nil || !writeResponse.Success() {
			return finish(false), nil
		}
	}
	return finish(true), nil
}

// canonicalDocumentURL uses the current App's returned metadata, not a guessed
// public host. A response for another token never identifies this document.
func (s *API) canonicalDocumentURL(ctx context.Context, documentID string) (string, error) {
	request := larkdrive.NewBatchQueryMetaReqBuilder().MetaRequest(larkdrive.NewMetaRequestBuilder().RequestDocs([]*larkdrive.RequestDoc{
		larkdrive.NewRequestDocBuilder().DocToken(documentID).DocType("docx").Build(),
	}).WithUrl(true).Build()).Build()
	startedAt := time.Now()
	response, err := s.drive.Meta.BatchQuery(ctx, request)
	if response != nil {
		s.logFeishuAPICall("drive.meta.batch_query", startedAt, &response.CodeError, err)
	} else {
		s.logFeishuAPICall("drive.meta.batch_query", startedAt, nil, err)
	}
	if err != nil || response == nil || !response.Success() || response.Data == nil {
		return "", fmt.Errorf("document canonical URL could not be read")
	}
	for _, meta := range response.Data.Metas {
		if meta == nil || meta.DocToken == nil || *meta.DocToken != documentID || meta.Url == nil {
			continue
		}
		u, parseErr := url.Parse(*meta.Url)
		if parseErr == nil && u.Scheme == "https" && u.Host != "" && u.User == nil && strings.TrimSuffix(u.Path, "/") == "/docx/"+documentID {
			return *meta.Url, nil
		}
	}
	return "", fmt.Errorf("document canonical URL is unavailable")
}

func documentPostCreateContext(operationCtx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	// A cancelled Run must not start new owner or announcement writes.
	return context.WithTimeout(operationCtx, timeout)
}

func (s *API) announceDocumentURL(operationCtx context.Context, target domain.ReplyTarget, url string) error {
	announcementCtx, cancelAnnouncement := documentPostCreateContext(operationCtx, documentAnnouncementTimeout)
	defer cancelAnnouncement()
	_, err := s.SendCurrentText(announcementCtx, target, url)
	return err
}

type permissionOwnerTransferClient interface {
	TransferOwner(context.Context, *larkdrive.TransferOwnerPermissionMemberReq, ...larkcore.RequestOptionFunc) (*larkdrive.TransferOwnerPermissionMemberResp, error)
}

type ownerTransferer interface {
	TransferOwner(context.Context, string, string) (bool, string)
}

type larkOwnerTransferer struct {
	client     permissionOwnerTransferClient
	logAPICall func(string, time.Time, *larkcore.CodeError, error)
}

func (t larkOwnerTransferer) TransferOwner(ctx context.Context, documentID, ownerOpenID string) (bool, string) {
	if t.client == nil || documentID == "" || ownerOpenID == "" {
		return false, "not_attempted"
	}
	request := larkdrive.NewTransferOwnerPermissionMemberReqBuilder().
		Token(documentID).
		Type(larkdrive.TokenTypeTransferOwnerPermissionMemberDocx).
		NeedNotification(false).
		RemoveOldOwner(false).
		OldOwnerPerm("full_access").
		Owner(larkdrive.NewOwnerBuilder().
			MemberType(larkdrive.MemberTypeTransferOwnerPermissionMemberOpenId).
			MemberId(ownerOpenID).
			Build()).
		Build()
	startedAt := time.Now()
	response, err := t.client.TransferOwner(ctx, request)
	if t.logAPICall != nil {
		if response != nil {
			t.logAPICall("drive.permission_member.transfer_owner", startedAt, &response.CodeError, err)
		} else {
			t.logAPICall("drive.permission_member.transfer_owner", startedAt, nil, err)
		}
	}
	if err != nil || response == nil {
		return false, "unknown"
	}
	if !response.Success() {
		return false, "rejected"
	}
	return true, "transferred"
}

func transferDocumentOwner(ctx context.Context, client ownerTransferer, documentID, ownerOpenID string) (bool, string) {
	if client == nil || documentID == "" || ownerOpenID == "" {
		return false, "not_attempted"
	}
	return client.TransferOwner(ctx, documentID, ownerOpenID)
}

// ReadDocument retrieves only the plain text for a document the current App
// can already access. Its caller owns delivery to the bound Run.
func (s *API) ReadDocument(ctx context.Context, documentID string) (string, error) {
	if documentID == "" {
		return "", fmt.Errorf("document id is invalid")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	startedAt := time.Now()
	response, err := s.docx.Document.RawContent(ctx, larkdocx.NewRawContentDocumentReqBuilder().DocumentId(documentID).Build())
	if response != nil {
		s.logFeishuAPICall("docx.document.raw_content", startedAt, &response.CodeError, err)
	} else {
		s.logFeishuAPICall("docx.document.raw_content", startedAt, nil, err)
	}
	if err != nil {
		return "", fmt.Errorf("read document: %w", err)
	}
	if response == nil || !response.Success() || response.Data == nil || response.Data.Content == nil {
		if response == nil {
			return "", errors.New("read document: empty response")
		}
		return "", fmt.Errorf("read document: code=%d", response.Code)
	}
	return *response.Data.Content, nil
}

func sanitizeConvertedBlocks(blocks []*larkdocx.Block) {
	for _, block := range blocks {
		if block != nil && block.Table != nil && block.Table.Property != nil {
			block.Table.Property.MergeInfo = nil
		}
	}
}

type documentBlockDescendantBatch struct {
	ChildrenID  []string
	Descendants []*larkdocx.Block
}

func planDocumentBlockDescendantBatches(rootIDs []string, blocks []*larkdocx.Block, limit int) ([]documentBlockDescendantBatch, error) {
	if limit <= 0 {
		return nil, fmt.Errorf("document descendant batch limit is invalid")
	}
	byID := make(map[string]*larkdocx.Block, len(blocks))
	for _, block := range blocks {
		if block == nil || block.BlockId == nil || *block.BlockId == "" {
			return nil, fmt.Errorf("converted document contains block without id")
		}
		if _, exists := byID[*block.BlockId]; exists {
			return nil, fmt.Errorf("converted document contains duplicate block id")
		}
		byID[*block.BlockId] = block
	}
	assigned := make(map[string]bool, len(byID))
	batch := documentBlockDescendantBatch{}
	var batches []documentBlockDescendantBatch
	flush := func() {
		if len(batch.ChildrenID) == 0 {
			return
		}
		batches = append(batches, batch)
		batch = documentBlockDescendantBatch{}
	}
	for _, rootID := range rootIDs {
		if rootID == "" {
			return nil, fmt.Errorf("converted document contains empty root block id")
		}
		subtreeIDs, err := convertedDocumentBlockSubtree(rootID, byID)
		if err != nil {
			return nil, err
		}
		if len(subtreeIDs) > limit {
			return nil, fmt.Errorf("converted document root block exceeds descendant batch limit: block_count=%d limit=%d", len(subtreeIDs), limit)
		}
		if len(batch.Descendants) > 0 && len(batch.Descendants)+len(subtreeIDs) > limit {
			flush()
		}
		batch.ChildrenID = append(batch.ChildrenID, rootID)
		for _, id := range subtreeIDs {
			if assigned[id] {
				return nil, fmt.Errorf("converted document block belongs to multiple roots")
			}
			assigned[id] = true
			batch.Descendants = append(batch.Descendants, byID[id])
		}
	}
	flush()
	if len(assigned) != len(byID) {
		return nil, fmt.Errorf("converted document contains descendants outside its root blocks")
	}
	return batches, nil
}

func convertedDocumentBlockSubtree(rootID string, byID map[string]*larkdocx.Block) ([]string, error) {
	visiting := make(map[string]bool)
	visited := make(map[string]bool)
	var walk func(string) ([]string, error)
	walk = func(id string) ([]string, error) {
		if visiting[id] {
			return nil, fmt.Errorf("converted document contains cyclic block hierarchy")
		}
		if visited[id] {
			return nil, fmt.Errorf("converted document block has multiple parents")
		}
		block, exists := byID[id]
		if !exists {
			return nil, fmt.Errorf("converted document references missing child block")
		}
		visiting[id] = true
		result := []string{id}
		for _, childID := range block.Children {
			childIDs, err := walk(childID)
			if err != nil {
				return nil, err
			}
			result = append(result, childIDs...)
		}
		delete(visiting, id)
		visited[id] = true
		return result, nil
	}
	return walk(rootID)
}
