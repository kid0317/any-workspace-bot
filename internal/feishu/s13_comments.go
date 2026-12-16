package feishu

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/toolcatalog"
	larkdrive "github.com/larksuite/oapi-sdk-go/v3/service/drive/v1"
)

type s13CommentArguments struct {
	DocumentURL   string `json:"document_url"`
	CommentID     string `json:"comment_id,omitempty"`
	Content       string `json:"content,omitempty"`
	PageToken     string `json:"page_token,omitempty"`
	PageSize      int    `json:"page_size,omitempty"`
	IncludeSolved *bool  `json:"include_solved,omitempty"`
	Resolved      *bool  `json:"resolved,omitempty"`
}

func (s *API) s13CommentAction(ctx context.Context, request domain.DocumentActionRequest) (json.RawMessage, error) {
	var arguments s13CommentArguments
	if json.Unmarshal(request.Arguments, &arguments) != nil {
		return nil, fmt.Errorf("comment parameters are invalid")
	}
	switch request.Tool {
	case toolcatalog.FeishuToolDocCommentsList:
		pageSize := arguments.PageSize
		if pageSize == 0 {
			pageSize = 50
		}
		if pageSize < 1 || pageSize > 100 {
			return nil, fmt.Errorf("comment page size is invalid")
		}
		builder := larkdrive.NewListFileCommentReqBuilder().FileToken(request.DocumentID).FileType(larkdrive.FileTypeListFileCommentDocx).PageSize(pageSize).IsWhole(true).NeedReaction(false)
		if arguments.PageToken != "" {
			builder.PageToken(arguments.PageToken)
		}
		response, err := s.drive.FileComment.List(ctx, builder.Build())
		if err != nil {
			return nil, fmt.Errorf("list comments: %w", err)
		}
		if response == nil || !response.Success() || response.Data == nil {
			return nil, s13ResponseError("list comments", response)
		}
		items := response.Data.Items
		if arguments.IncludeSolved != nil && !*arguments.IncludeSolved {
			filtered := items[:0]
			for _, item := range items {
				if item != nil && (item.IsSolved == nil || !*item.IsSolved) {
					filtered = append(filtered, item)
				}
			}
			items = filtered
		}
		result := map[string]any{"comments": items}
		if response.Data.HasMore != nil && *response.Data.HasMore && response.Data.PageToken != nil {
			result["next_action"] = map[string]any{"tool": request.Tool, "arguments": map[string]any{"document_url": arguments.DocumentURL, "page_token": *response.Data.PageToken, "page_size": pageSize}}
		}
		return s13JSON(result)
	case toolcatalog.FeishuToolDocCommentCreate:
		if arguments.Content == "" {
			return nil, fmt.Errorf("comment content is invalid")
		}
		content := s13ReplyContent(arguments.Content)
		comment := larkdrive.NewFileCommentBuilder().IsWhole(true).ReplyList(larkdrive.NewReplyListBuilder().Replies([]*larkdrive.FileCommentReply{larkdrive.NewFileCommentReplyBuilder().Content(content).Build()}).Build()).Build()
		response, err := s.drive.FileComment.Create(ctx, larkdrive.NewCreateFileCommentReqBuilder().FileToken(request.DocumentID).FileType(larkdrive.FileTypeCreateFileCommentDocx).FileComment(comment).Build())
		if err != nil {
			return nil, fmt.Errorf("create comment: %w", err)
		}
		if response == nil || !response.Success() || response.Data == nil || response.Data.CommentId == nil {
			return nil, s13ResponseError("create comment", response)
		}
		readBack, err := s.s13GetComment(ctx, request.DocumentID, *response.Data.CommentId)
		if err != nil {
			return nil, fmt.Errorf("read back created comment: %w", err)
		}
		if readBack.CommentId == nil || *readBack.CommentId != *response.Data.CommentId {
			return nil, fmt.Errorf("created comment read-back mismatch")
		}
		return s13JSON(map[string]any{"comment_id": *response.Data.CommentId, "comment": readBack, "read_back": true})
	case toolcatalog.FeishuToolDocCommentReply:
		if arguments.CommentID == "" || arguments.Content == "" {
			return nil, fmt.Errorf("comment reply parameters are invalid")
		}
		content := s13ReplyContent(arguments.Content)
		body := larkdrive.NewCreateFileCommentReplyReqBodyBuilder().Content(content).Build()
		startedAt := time.Now()
		response, err := s.drive.FileCommentReply.Create(ctx, larkdrive.NewCreateFileCommentReplyReqBuilder().FileToken(request.DocumentID).FileType(larkdrive.FileTypeCreateFileCommentReplyDocx).CommentId(arguments.CommentID).Body(body).Build())
		if response != nil {
			s.logFeishuAPICall("drive.file_comment_reply.create", startedAt, &response.CodeError, err)
		} else {
			s.logFeishuAPICall("drive.file_comment_reply.create", startedAt, nil, err)
		}
		if err != nil {
			return nil, fmt.Errorf("create comment reply: %w", err)
		}
		if response != nil && response.Code == 1069302 {
			return nil, fmt.Errorf("this comment does not accept additional replies; whole-document comments created by doc_comment_create have this Feishu limitation, so create a new whole-document comment instead")
		}
		if response == nil || !response.Success() || response.Data == nil || response.Data.ReplyId == nil {
			return nil, s13ResponseError("create comment reply", response)
		}
		readBack, err := s.s13GetComment(ctx, request.DocumentID, arguments.CommentID)
		if err != nil {
			return nil, fmt.Errorf("read back created comment reply: %w", err)
		}
		if readBack.ReplyList != nil {
			for _, reply := range readBack.ReplyList.Replies {
				if reply != nil && reply.ReplyId != nil && *reply.ReplyId == *response.Data.ReplyId {
					return s13JSON(map[string]any{"reply_id": *response.Data.ReplyId, "reply": reply, "read_back": true})
				}
			}
		}
		return nil, fmt.Errorf("created comment reply read-back mismatch")
	case toolcatalog.FeishuToolDocCommentResolve:
		if arguments.CommentID == "" || arguments.Resolved == nil {
			return nil, fmt.Errorf("comment resolution parameters are invalid")
		}
		current, err := s.s13GetComment(ctx, request.DocumentID, arguments.CommentID)
		if err != nil {
			return nil, err
		}
		if current.IsSolved != nil && *current.IsSolved == *arguments.Resolved {
			return s13JSON(map[string]any{"comment_id": arguments.CommentID, "resolved": *arguments.Resolved, "outcome": "already_in_state"})
		}
		body := larkdrive.NewPatchFileCommentReqBodyBuilder().IsSolved(*arguments.Resolved).Build()
		response, err := s.drive.FileComment.Patch(ctx, larkdrive.NewPatchFileCommentReqBuilder().FileToken(request.DocumentID).FileType(larkdrive.FileTypePatchFileCommentDocx).CommentId(arguments.CommentID).Body(body).Build())
		if err != nil {
			return nil, fmt.Errorf("resolve comment: %w", err)
		}
		if response == nil || !response.Success() {
			return nil, s13ResponseError("resolve comment", response)
		}
		readBack, err := s.s13GetComment(ctx, request.DocumentID, arguments.CommentID)
		if err != nil {
			return nil, err
		}
		if readBack.IsSolved == nil || *readBack.IsSolved != *arguments.Resolved {
			return nil, fmt.Errorf("comment resolution read-back mismatch")
		}
		return s13JSON(map[string]any{"comment_id": arguments.CommentID, "resolved": *arguments.Resolved, "outcome": "updated", "read_back": true})
	default:
		return nil, fmt.Errorf("comment action is invalid")
	}
}

func s13ReplyContent(text string) *larkdrive.ReplyContent {
	element := larkdrive.NewReplyElementBuilder().Type("text_run").TextRun(larkdrive.NewTextRunBuilder().Text(text).Build()).Build()
	return larkdrive.NewReplyContentBuilder().Elements([]*larkdrive.ReplyElement{element}).Build()
}

func (s *API) s13GetComment(ctx context.Context, documentID, commentID string) (*larkdrive.GetFileCommentRespData, error) {
	response, err := s.drive.FileComment.Get(ctx, larkdrive.NewGetFileCommentReqBuilder().FileToken(documentID).FileType(larkdrive.FileTypeGetFileCommentDocx).CommentId(commentID).NeedReaction(false).Build())
	if err != nil {
		return nil, fmt.Errorf("get comment: %w", err)
	}
	if response == nil || !response.Success() || response.Data == nil {
		return nil, s13ResponseError("get comment", response)
	}
	return response.Data, nil
}
