package feishu

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/toolcatalog"
	larkdocx "github.com/larksuite/oapi-sdk-go/v3/service/docx/v1"
)

var s13CodeLanguages = func() map[string]int {
	names := []string{
		"plain_text", "abap", "ada", "apache", "apex", "assembly", "bash", "csharp", "cpp", "c", "cobol", "css", "coffeescript", "d", "dart", "delphi", "django", "dockerfile", "erlang", "fortran", "foxpro", "go", "groovy", "html", "htmlbars", "http", "haskell", "json", "java", "javascript", "julia", "kotlin", "latex", "lisp", "logo", "lua", "matlab", "makefile", "markdown", "nginx", "objective_c", "openedge_abl", "php", "perl", "postscript", "powershell", "prolog", "protobuf", "python", "r", "rpg", "ruby", "rust", "sas", "scss", "sql", "scala", "scheme", "scratch", "shell", "swift", "thrift", "typescript", "vbscript", "visual_basic", "xml", "yaml", "cmake", "diff", "gherkin", "graphql", "opengl_shading_language", "properties", "solidity", "toml",
	}
	values := make(map[string]int, len(names))
	for index, name := range names {
		values[name] = index + 1
	}
	return values
}()

var s13BlockBackgroundColors = map[string]string{
	"light_gray": "LightGrayBackground", "light_red": "LightRedBackground", "light_orange": "LightOrangeBackground", "light_yellow": "LightYellowBackground", "light_green": "LightGreenBackground", "light_blue": "LightBlueBackground", "light_purple": "LightPurpleBackground", "pale_gray": "PaleGrayBackground", "dark_gray": "DarkGrayBackground", "dark_red": "DarkRedBackground", "dark_orange": "DarkOrangeBackground", "dark_yellow": "DarkYellowBackground", "dark_green": "DarkGreenBackground", "dark_blue": "DarkBlueBackground", "dark_purple": "DarkPurpleBackground",
}

var s13IndentationLevels = map[string]string{"none": "NoIndent", "one_level": "OneLevelIndent"}

type s13ContentInsertArguments struct {
	ExpectedRevision int          `json:"expected_revision_id"`
	Placement        s13Placement `json:"placement"`
	Source           struct {
		Markdown string `json:"markdown"`
	} `json:"source"`
}

func (s *API) s13ContentInsert(ctx context.Context, request domain.DocumentActionRequest) (json.RawMessage, error) {
	var arguments s13ContentInsertArguments
	if err := json.Unmarshal(request.Arguments, &arguments); err != nil || arguments.ExpectedRevision < 0 || arguments.Source.Markdown == "" {
		return nil, fmt.Errorf("content insertion parameters are invalid")
	}
	if err := s.s13RequireRevision(ctx, request.DocumentID, arguments.ExpectedRevision); err != nil {
		return nil, err
	}
	parentID, index, err := s.s13ResolvePlacement(ctx, request.DocumentID, arguments.ExpectedRevision, arguments.Placement)
	if err != nil {
		return nil, err
	}
	startedAt := time.Now()
	converted, err := s.docx.Document.Convert(ctx, larkdocx.NewConvertDocumentReqBuilder().Body(larkdocx.NewConvertDocumentReqBodyBuilder().ContentType(larkdocx.OpenAPIConvertContentToDocXBlocksContentTypeMarkdown).Content(arguments.Source.Markdown).Build()).Build())
	if converted != nil {
		s.logFeishuAPICall("docx.document.convert.s13", startedAt, &converted.CodeError, err)
	} else {
		s.logFeishuAPICall("docx.document.convert.s13", startedAt, nil, err)
	}
	if err != nil {
		return nil, fmt.Errorf("convert markdown: %w", err)
	}
	if converted == nil || !converted.Success() || converted.Data == nil || len(converted.Data.FirstLevelBlockIds) == 0 || len(converted.Data.Blocks) == 0 {
		return nil, s13ResponseError("convert markdown", converted)
	}
	if len(converted.Data.BlockIdToImageUrls) != 0 {
		return nil, fmt.Errorf("markdown contains remote images; use doc_media_insert with a local file")
	}
	sanitizeConvertedBlocks(converted.Data.Blocks)
	batches, err := planDocumentBlockDescendantBatches(converted.Data.FirstLevelBlockIds, converted.Data.Blocks, maxDocumentDescendantBlocks)
	if err != nil {
		return nil, fmt.Errorf("plan converted blocks: %w", err)
	}
	revision := arguments.ExpectedRevision
	inserted := make([]string, 0, len(converted.Data.FirstLevelBlockIds))
	for batchIndex, batch := range batches {
		batchPosition := index
		if batchPosition >= 0 {
			batchPosition += len(inserted)
		}
		body := larkdocx.NewCreateDocumentBlockDescendantReqBodyBuilder().ChildrenId(batch.ChildrenID).Descendants(batch.Descendants).Index(batchPosition).Build()
		token := s13ClientToken(fmt.Sprintf("s13-insert-%d-", batchIndex), request.Arguments)
		startedAt = time.Now()
		response, err := s.docx.DocumentBlockDescendant.Create(ctx, larkdocx.NewCreateDocumentBlockDescendantReqBuilder().DocumentId(request.DocumentID).BlockId(parentID).DocumentRevisionId(revision).ClientToken(token).Body(body).Build())
		if response != nil {
			s.logFeishuAPICall("docx.document_block_descendant.create.s13", startedAt, &response.CodeError, err)
		} else {
			s.logFeishuAPICall("docx.document_block_descendant.create.s13", startedAt, nil, err)
		}
		if err != nil {
			return nil, fmt.Errorf("insert converted blocks: %w", err)
		}
		if response == nil || !response.Success() || response.Data == nil || response.Data.DocumentRevisionId == nil {
			return nil, s13ResponseError("insert converted blocks", response)
		}
		revision = *response.Data.DocumentRevisionId
		for _, relation := range response.Data.BlockIdRelations {
			if relation != nil && relation.BlockId != nil {
				inserted = append(inserted, *relation.BlockId)
			}
		}
		if len(response.Data.BlockIdRelations) == 0 {
			for _, block := range response.Data.Children {
				if block != nil && block.BlockId != nil {
					inserted = append(inserted, *block.BlockId)
				}
			}
		}
	}
	return s13JSON(map[string]any{"inserted_block_ids": inserted, "revision_id": revision})
}

type s13StructuredUpdateArguments struct {
	BlockID          string          `json:"block_id"`
	ExpectedRevision int             `json:"expected_revision_id"`
	Style            json.RawMessage `json:"style,omitempty"`
	Change           json.RawMessage `json:"change,omitempty"`
}

func (s *API) s13StructuredBlockUpdate(ctx context.Context, request domain.DocumentActionRequest) (json.RawMessage, error) {
	var arguments s13StructuredUpdateArguments
	if err := json.Unmarshal(request.Arguments, &arguments); err != nil || arguments.BlockID == "" || arguments.ExpectedRevision < 0 {
		return nil, fmt.Errorf("structured block update parameters are invalid")
	}
	if err := s.s13RequireRevision(ctx, request.DocumentID, arguments.ExpectedRevision); err != nil {
		return nil, err
	}
	update, err := s13BuildStructuredUpdate(request.Tool, arguments)
	if err != nil {
		return nil, err
	}
	token := s13ClientToken("s13-structured-", request.Arguments)
	response, err := s.docx.DocumentBlock.Patch(ctx, larkdocx.NewPatchDocumentBlockReqBuilder().DocumentId(request.DocumentID).BlockId(arguments.BlockID).DocumentRevisionId(arguments.ExpectedRevision).ClientToken(token).UpdateBlockRequest(update).Build())
	if err != nil {
		return nil, fmt.Errorf("update structured block: %w", err)
	}
	if response == nil || !response.Success() || response.Data == nil || response.Data.DocumentRevisionId == nil || response.Data.Block == nil {
		return nil, s13ResponseError("update structured block", response)
	}
	return s13JSON(map[string]any{"block": response.Data.Block, "affected_block_ids": []string{arguments.BlockID}, "revision_id": *response.Data.DocumentRevisionId})
}

func s13BuildStructuredUpdate(tool string, arguments s13StructuredUpdateArguments) (*larkdocx.UpdateBlockRequest, error) {
	builder := larkdocx.NewUpdateBlockRequestBuilder()
	switch tool {
	case toolcatalog.FeishuToolDocBlockStyleUpdate:
		var style struct {
			Align            *string `json:"align"`
			Done             *bool   `json:"done"`
			Folded           *bool   `json:"folded"`
			CodeLanguage     *string `json:"code_language"`
			Wrap             *bool   `json:"wrap"`
			BackgroundColor  *string `json:"background_color"`
			IndentationLevel *string `json:"indentation_level"`
			Sequence         *string `json:"sequence"`
		}
		if json.Unmarshal(arguments.Style, &style) != nil {
			return nil, fmt.Errorf("text style is invalid")
		}
		textStyle, fields := larkdocx.NewTextStyleBuilder(), make([]int, 0, 8)
		if style.Align != nil {
			align := map[string]int{"left": 1, "center": 2, "right": 3}[*style.Align]
			if align == 0 {
				return nil, fmt.Errorf("text alignment is invalid")
			}
			textStyle.Align(align)
			fields = append(fields, 1)
		}
		if style.Done != nil {
			textStyle.Done(*style.Done)
			fields = append(fields, 2)
		}
		if style.Folded != nil {
			textStyle.Folded(*style.Folded)
			fields = append(fields, 3)
		}
		if style.CodeLanguage != nil {
			language, ok := s13CodeLanguages[*style.CodeLanguage]
			if !ok {
				return nil, fmt.Errorf("code language is invalid")
			}
			textStyle.Language(language)
			fields = append(fields, 4)
		}
		if style.Wrap != nil {
			textStyle.Wrap(*style.Wrap)
			fields = append(fields, 5)
		}
		if style.BackgroundColor != nil {
			color, ok := s13BlockBackgroundColors[*style.BackgroundColor]
			if !ok {
				return nil, fmt.Errorf("background color is invalid")
			}
			textStyle.BackgroundColor(color)
			fields = append(fields, 6)
		}
		if style.IndentationLevel != nil {
			level, ok := s13IndentationLevels[*style.IndentationLevel]
			if !ok {
				return nil, fmt.Errorf("indentation level is invalid")
			}
			textStyle.IndentationLevel(level)
			fields = append(fields, 7)
		}
		if style.Sequence != nil {
			textStyle.Sequence(*style.Sequence)
			fields = append(fields, 8)
		}
		if len(fields) == 0 {
			return nil, fmt.Errorf("text style is empty")
		}
		return builder.UpdateTextStyle(larkdocx.NewUpdateTextStyleRequestBuilder().Style(textStyle.Build()).Fields(fields).Build()).Build(), nil
	case toolcatalog.FeishuToolDocTableUpdate:
		var change struct {
			Operation    string `json:"operation"`
			ColumnWidth  *int   `json:"column_width"`
			ColumnIndex  *int   `json:"column_index"`
			RowIndex     int    `json:"row_index"`
			Start        int    `json:"start"`
			End          int    `json:"end"`
			StartRow     int    `json:"start_row"`
			StartColumn  int    `json:"start_column"`
			EndRow       int    `json:"end_row"`
			EndColumn    int    `json:"end_column"`
			Row          int    `json:"row"`
			Column       int    `json:"column"`
			HeaderRow    *bool  `json:"header_row"`
			HeaderColumn *bool  `json:"header_column"`
		}
		if json.Unmarshal(arguments.Change, &change) != nil || change.Operation == "" {
			return nil, fmt.Errorf("table change is invalid")
		}
		switch change.Operation {
		case "update_properties":
			property := larkdocx.NewUpdateTablePropertyRequestBuilder()
			if change.ColumnWidth != nil {
				property.ColumnWidth(*change.ColumnWidth)
			}
			if change.ColumnIndex != nil {
				property.ColumnIndex(*change.ColumnIndex)
			}
			if change.HeaderRow != nil {
				property.HeaderRow(*change.HeaderRow)
			}
			if change.HeaderColumn != nil {
				property.HeaderColumn(*change.HeaderColumn)
			}
			return builder.UpdateTableProperty(property.Build()).Build(), nil
		case "insert_row":
			return builder.InsertTableRow(larkdocx.NewInsertTableRowRequestBuilder().RowIndex(change.RowIndex).Build()).Build(), nil
		case "delete_rows":
			return builder.DeleteTableRows(larkdocx.NewDeleteTableRowsRequestBuilder().RowStartIndex(change.Start).RowEndIndex(change.End).Build()).Build(), nil
		case "insert_column":
			if change.ColumnIndex == nil {
				return nil, fmt.Errorf("table column index is required")
			}
			return builder.InsertTableColumn(larkdocx.NewInsertTableColumnRequestBuilder().ColumnIndex(*change.ColumnIndex).Build()).Build(), nil
		case "delete_columns":
			return builder.DeleteTableColumns(larkdocx.NewDeleteTableColumnsRequestBuilder().ColumnStartIndex(change.Start).ColumnEndIndex(change.End).Build()).Build(), nil
		case "merge_cells":
			return builder.MergeTableCells(larkdocx.NewMergeTableCellsRequestBuilder().RowStartIndex(change.StartRow).ColumnStartIndex(change.StartColumn).RowEndIndex(change.EndRow).ColumnEndIndex(change.EndColumn).Build()).Build(), nil
		case "unmerge_cells":
			return builder.UnmergeTableCells(larkdocx.NewUnmergeTableCellsRequestBuilder().RowIndex(change.Row).ColumnIndex(change.Column).Build()).Build(), nil
		}
	case toolcatalog.FeishuToolDocGridUpdate:
		var change struct {
			Operation   string `json:"operation"`
			Position    string `json:"position"`
			AfterColumn int    `json:"after_column"`
			ColumnIndex int    `json:"column_index"`
			WidthRatios []int  `json:"width_ratios"`
		}
		if json.Unmarshal(arguments.Change, &change) != nil || change.Operation == "" {
			return nil, fmt.Errorf("grid change is invalid")
		}
		switch change.Operation {
		case "insert_column":
			index := -1
			if change.Position == "after" {
				index = change.AfterColumn + 1
			}
			return builder.InsertGridColumn(larkdocx.NewInsertGridColumnRequestBuilder().ColumnIndex(index).Build()).Build(), nil
		case "delete_column":
			return builder.DeleteGridColumn(larkdocx.NewDeleteGridColumnRequestBuilder().ColumnIndex(change.ColumnIndex).Build()).Build(), nil
		case "set_width_ratios":
			return builder.UpdateGridColumnWidthRatio(larkdocx.NewUpdateGridColumnWidthRatioRequestBuilder().WidthRatios(change.WidthRatios).Build()).Build(), nil
		}
	case toolcatalog.FeishuToolDocTaskUpdate:
		var change struct {
			TaskID *string `json:"task_id"`
			Folded *bool   `json:"folded"`
		}
		if json.Unmarshal(arguments.Change, &change) != nil || (change.TaskID == nil && change.Folded == nil) {
			return nil, fmt.Errorf("task change is invalid")
		}
		task := larkdocx.NewUpdateTaskRequestBuilder()
		if change.TaskID != nil {
			task.TaskId(*change.TaskID)
		}
		if change.Folded != nil {
			task.Folded(*change.Folded)
		}
		return builder.UpdateTask(task.Build()).Build(), nil
	}
	return nil, fmt.Errorf("structured block update operation is invalid")
}

type s13DeleteArguments struct {
	BlockIDs         []string `json:"block_ids"`
	ExpectedRevision int      `json:"expected_revision_id"`
}
type s13DeleteRange struct {
	Parent     string `json:"parent_block_id"`
	Start, End int
}

func (s *API) s13BlocksDelete(ctx context.Context, request domain.DocumentActionRequest) (json.RawMessage, error) {
	var arguments s13DeleteArguments
	if json.Unmarshal(request.Arguments, &arguments) != nil || len(arguments.BlockIDs) == 0 || arguments.ExpectedRevision < 0 {
		return nil, fmt.Errorf("block deletion parameters are invalid")
	}
	if err := s.s13RequireRevision(ctx, request.DocumentID, arguments.ExpectedRevision); err != nil {
		return nil, err
	}
	before := map[string]any{"revision_id": arguments.ExpectedRevision, "block_ids": arguments.BlockIDs}
	if request.Apply {
		if err := s13VerifyExpectedBefore(request.ExpectedBefore, before); err != nil {
			return nil, err
		}
	}
	ranges, err := s.s13DeletionRanges(ctx, request.DocumentID, arguments.ExpectedRevision, arguments.BlockIDs)
	if err != nil {
		return nil, err
	}
	if request.Preview {
		return s13JSON(map[string]any{"before": before, "after": map[string]any{"deleted_block_ids": arguments.BlockIDs}, "ranges": ranges})
	}
	if !request.Apply {
		return nil, fmt.Errorf("block deletion requires preview and apply")
	}
	revision := arguments.ExpectedRevision
	for index := len(ranges) - 1; index >= 0; index-- {
		range_ := ranges[index]
		body := larkdocx.NewBatchDeleteDocumentBlockChildrenReqBodyBuilder().StartIndex(range_.Start).EndIndex(range_.End).Build()
		token := s13ClientToken(fmt.Sprintf("s13-delete-%d-", index), request.Arguments)
		response, err := s.docx.DocumentBlockChildren.BatchDelete(ctx, larkdocx.NewBatchDeleteDocumentBlockChildrenReqBuilder().DocumentId(request.DocumentID).BlockId(range_.Parent).DocumentRevisionId(revision).ClientToken(token).Body(body).Build())
		if err != nil {
			return nil, fmt.Errorf("delete blocks: %w", err)
		}
		if response == nil || !response.Success() || response.Data == nil || response.Data.DocumentRevisionId == nil {
			return nil, s13ResponseError("delete blocks", response)
		}
		revision = *response.Data.DocumentRevisionId
	}
	deleted := make(map[string]struct{}, len(arguments.BlockIDs))
	for _, blockID := range arguments.BlockIDs {
		deleted[blockID] = struct{}{}
	}
	verifiedParents := make(map[string]struct{}, len(ranges))
	for _, range_ := range ranges {
		if _, verified := verifiedParents[range_.Parent]; verified {
			continue
		}
		parent, err := s.s13GetBlock(ctx, request.DocumentID, range_.Parent, revision)
		if err != nil {
			return nil, fmt.Errorf("read back deleted blocks: %w", err)
		}
		if !s13DeletedBlocksAbsent(parent, deleted) {
			return nil, fmt.Errorf("deleted blocks read-back mismatch")
		}
		verifiedParents[range_.Parent] = struct{}{}
	}
	return s13JSON(map[string]any{"deleted_block_ids": arguments.BlockIDs, "revision_id": revision, "read_back": true})
}

func s13DeletedBlocksAbsent(parent *larkdocx.Block, deleted map[string]struct{}) bool {
	if parent == nil {
		return false
	}
	for _, childID := range parent.Children {
		if _, shouldBeDeleted := deleted[childID]; shouldBeDeleted {
			return false
		}
	}
	return true
}

func (s *API) s13DeletionRanges(ctx context.Context, documentID string, revision int, blockIDs []string) ([]s13DeleteRange, error) {
	grouped := map[string][]int{}
	for _, blockID := range blockIDs {
		if blockID == documentID {
			return nil, fmt.Errorf("page root cannot be deleted")
		}
		block, err := s.s13GetBlock(ctx, documentID, blockID, revision)
		if err != nil {
			return nil, err
		}
		if block.ParentId == nil || *block.ParentId == "" {
			return nil, fmt.Errorf("block parent is unavailable")
		}
		parent, err := s.s13GetBlock(ctx, documentID, *block.ParentId, revision)
		if err != nil {
			return nil, err
		}
		found := -1
		for index, child := range parent.Children {
			if child == blockID {
				found = index
				break
			}
		}
		if found < 0 {
			return nil, fmt.Errorf("block is absent from parent")
		}
		grouped[*block.ParentId] = append(grouped[*block.ParentId], found)
	}
	ranges := make([]s13DeleteRange, 0, len(blockIDs))
	for parent, indexes := range grouped {
		sort.Ints(indexes)
		start, previous := indexes[0], indexes[0]
		for _, index := range indexes[1:] {
			if index != previous+1 {
				ranges = append(ranges, s13DeleteRange{Parent: parent, Start: start, End: previous + 1})
				start = index
			}
			previous = index
		}
		ranges = append(ranges, s13DeleteRange{Parent: parent, Start: start, End: previous + 1})
	}
	sort.Slice(ranges, func(i, j int) bool {
		if ranges[i].Parent == ranges[j].Parent {
			return ranges[i].Start < ranges[j].Start
		}
		return ranges[i].Parent < ranges[j].Parent
	})
	return ranges, nil
}
