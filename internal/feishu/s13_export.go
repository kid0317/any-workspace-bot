package feishu

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/toolcatalog"
	larkdrive "github.com/larksuite/oapi-sdk-go/v3/service/drive/v1"
)

type s13ExportArguments struct{ Format, FileName, ExportTicket string }
type s13ExportTicket struct{ DocumentID, Ticket, FileName, Format string }

func (s *API) s13ExportAction(ctx context.Context, request domain.DocumentActionRequest) (json.RawMessage, error) {
	var raw map[string]json.RawMessage
	if json.Unmarshal(request.Arguments, &raw) != nil {
		return nil, fmt.Errorf("export parameters are invalid")
	}
	if request.Tool == toolcatalog.FeishuToolDocExportStart {
		format := s13RawString(raw["format"])
		if format != "docx" && format != "pdf" {
			return nil, fmt.Errorf("export format is invalid")
		}
		fileName := s13RawString(raw["file_name"])
		if fileName == "" {
			fileName = "feishu-document." + format
		}
		fileName = s13SafeFileName(fileName)
		if fileName == "" {
			return nil, fmt.Errorf("export file name is invalid")
		}
		task := larkdrive.NewExportTaskBuilder().FileExtension(format).Token(request.DocumentID).Type("docx").FileName(strings.TrimSuffix(fileName, filepath.Ext(fileName))).Build()
		response, err := s.drive.ExportTask.Create(ctx, larkdrive.NewCreateExportTaskReqBuilder().ExportTask(task).Build())
		if err != nil {
			return nil, fmt.Errorf("start export: %w", err)
		}
		if response == nil || !response.Success() || response.Data == nil || response.Data.Ticket == nil {
			return nil, s13ResponseError("start export", response)
		}
		ticket := s13EncodeExportTicket(s13ExportTicket{DocumentID: request.DocumentID, Ticket: *response.Data.Ticket, FileName: fileName, Format: format})
		return s13JSON(map[string]any{"export_ticket": ticket, "status": "pending", "next_action": map[string]any{"tool": toolcatalog.FeishuToolDocExportGet, "arguments": map[string]any{"export_ticket": ticket}}})
	}
	encodedTicket := s13RawString(raw["export_ticket"])
	ticket, err := s13DecodeExportTicket(encodedTicket)
	if err != nil {
		return nil, err
	}
	response, err := s.drive.ExportTask.Get(ctx, larkdrive.NewGetExportTaskReqBuilder().Ticket(ticket.Ticket).Token(ticket.DocumentID).Build())
	if err != nil {
		return nil, fmt.Errorf("get export: %w", err)
	}
	if response == nil || !response.Success() || response.Data == nil || response.Data.Result == nil || response.Data.Result.JobStatus == nil {
		return nil, s13ResponseError("get export", response)
	}
	result := response.Data.Result
	if *result.JobStatus == 1 || *result.JobStatus == 2 {
		return s13JSON(map[string]any{"export_ticket": encodedTicket, "status": "pending", "next_action": map[string]any{"tool": toolcatalog.FeishuToolDocExportGet, "arguments": map[string]any{"export_ticket": encodedTicket}}})
	}
	if *result.JobStatus != 0 || result.FileToken == nil {
		return nil, fmt.Errorf("export failed with status %d", *result.JobStatus)
	}
	download, err := s.drive.ExportTask.Download(ctx, larkdrive.NewDownloadExportTaskReqBuilder().FileToken(*result.FileToken).Build())
	if err != nil {
		return nil, fmt.Errorf("download export: %w", err)
	}
	if download == nil || download.File == nil {
		return nil, fmt.Errorf("download export: empty response")
	}
	root := request.WorkspaceDir
	if root == "" {
		root = os.TempDir()
	}
	outputDir := filepath.Join(root, "tmp_file")
	if err := os.MkdirAll(outputDir, 0o700); err != nil {
		return nil, fmt.Errorf("create export directory: %w", err)
	}
	path := filepath.Join(outputDir, ticket.FileName)
	contents, err := io.ReadAll(download.File)
	if err != nil {
		return nil, fmt.Errorf("read export download: %w", err)
	}
	if err := os.WriteFile(path, contents, 0o600); err != nil {
		return nil, fmt.Errorf("write export: %w", err)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(contents))
	return s13JSON(map[string]any{"export_ticket": encodedTicket, "status": "completed", "file": map[string]any{"path": path, "size": len(contents), "sha256": digest}})
}

func s13RawString(raw json.RawMessage) string {
	var value string
	_ = json.Unmarshal(raw, &value)
	return value
}
func s13EncodeExportTicket(ticket s13ExportTicket) string {
	encoded, _ := json.Marshal(ticket)
	return base64.RawURLEncoding.EncodeToString(encoded)
}
func s13DecodeExportTicket(value string) (s13ExportTicket, error) {
	var ticket s13ExportTicket
	encoded, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil || json.Unmarshal(encoded, &ticket) != nil || ticket.DocumentID == "" || ticket.Ticket == "" || ticket.FileName == "" || s13SafeFileName(ticket.FileName) != ticket.FileName || ticket.Format != "docx" && ticket.Format != "pdf" {
		return ticket, fmt.Errorf("export ticket is invalid")
	}
	return ticket, nil
}

func s13SafeFileName(value string) string {
	value = filepath.Base(strings.Map(func(character rune) rune {
		if character < 32 || character == '/' || character == '\\' {
			return -1
		}
		return character
	}, value))
	if value == "." || value == "" || len(value) > 255 {
		return ""
	}
	return value
}
