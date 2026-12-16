package toolcatalog

import "encoding/json"

const (
	S13ToolCatalogVersion           = "s13-feishu-doc-v3"
	S13FeishuOnlyToolCatalogVersion = "s13-feishu-doc-v3-feishu-only"

	FeishuToolDocInfoGet            = "feishu.doc_info_get"
	FeishuToolDocBlocksList         = "feishu.doc_blocks_list"
	FeishuToolDocBlockGet           = "feishu.doc_block_get"
	FeishuToolDocContentInsert      = "feishu.doc_content_insert"
	FeishuToolDocBlockTextReplace   = "feishu.doc_block_text_replace"
	FeishuToolDocBlockStyleUpdate   = "feishu.doc_block_text_style_update"
	FeishuToolDocTableUpdate        = "feishu.doc_table_update"
	FeishuToolDocGridUpdate         = "feishu.doc_grid_update"
	FeishuToolDocTaskUpdate         = "feishu.doc_task_update"
	FeishuToolDocBlocksDelete       = "feishu.doc_blocks_delete"
	FeishuToolDocMediaInsert        = "feishu.doc_media_insert"
	FeishuToolDocMediaReplace       = "feishu.doc_media_replace"
	FeishuToolDocCommentsList       = "feishu.doc_comments_list"
	FeishuToolDocCommentCreate      = "feishu.doc_comment_create"
	FeishuToolDocCommentReply       = "feishu.doc_comment_reply"
	FeishuToolDocCommentResolve     = "feishu.doc_comment_resolve"
	FeishuToolDocPermissionsGet     = "feishu.doc_permissions_get"
	FeishuToolDocCollaboratorsList  = "feishu.doc_collaborators_list"
	FeishuToolDocCollaboratorAdd    = "feishu.doc_collaborator_add"
	FeishuToolDocCollaboratorUpdate = "feishu.doc_collaborator_update"
	FeishuToolDocCollaboratorRemove = "feishu.doc_collaborator_remove"
	FeishuToolDocPublicAccessSet    = "feishu.doc_public_access_set"
	FeishuToolDocExportStart        = "feishu.doc_export_start"
	FeishuToolDocExportGet          = "feishu.doc_export_get"
)

const (
	documentURLProperty = `"document_url":{"type":"string","minLength":1,"maxLength":2048,"description":"A full https Feishu or Lark docx URL returned by a document tool or supplied by the user."}`
	revisionProperty    = `"expected_revision_id":{"type":"integer","minimum":0,"description":"The latest revision_id returned by doc_info_get, doc_blocks_list, or a previous document write. Never use -1."}`
	atRevisionProperty  = `"at_revision_id":{"type":"integer","minimum":0,"description":"The revision_id returned by the first doc_blocks_list page; reuse it unchanged for continuation reads."}`
	blockIDProperty     = `"block_id":{"type":"string","minLength":1,"maxLength":256}`
	pageSizeProperty    = `"page_size":{"type":"integer","minimum":1,"maximum":100,"default":50}`
	pageTokenProperty   = `"page_token":{"type":"string","minLength":1,"maxLength":2048}`
)

var placementSchema = `{"oneOf":[` +
	`{"type":"object","additionalProperties":false,"required":["where","parent_block_id"],"properties":{"where":{"const":"start"},"parent_block_id":{"type":"string","minLength":1,"maxLength":256}}},` +
	`{"type":"object","additionalProperties":false,"required":["where","parent_block_id"],"properties":{"where":{"const":"end"},"parent_block_id":{"type":"string","minLength":1,"maxLength":256}}},` +
	`{"type":"object","additionalProperties":false,"required":["where","anchor_block_id"],"properties":{"where":{"const":"before"},"anchor_block_id":{"type":"string","minLength":1,"maxLength":256}}},` +
	`{"type":"object","additionalProperties":false,"required":["where","anchor_block_id"],"properties":{"where":{"const":"after"},"anchor_block_id":{"type":"string","minLength":1,"maxLength":256}}},` +
	`{"type":"object","additionalProperties":false,"required":["where","parent_block_id","index"],"properties":{"where":{"const":"at_index"},"parent_block_id":{"type":"string","minLength":1,"maxLength":256},"index":{"type":"integer","minimum":0}}}` +
	`]}`

var markdownSourceSchema = `{"oneOf":[` +
	`{"type":"object","additionalProperties":false,"required":["markdown"],"properties":{"markdown":{"type":"string","minLength":1,"maxLength":200000}}},` +
	`{"type":"object","additionalProperties":false,"required":["markdown_ref"],"properties":{"markdown_ref":{"type":"string","minLength":1,"maxLength":4096,"pattern":"^/","description":"An absolute local path to a UTF-8 Markdown file."}}}` +
	`]}`

var collaboratorTargetSchema = `{"oneOf":[` +
	`{"type":"object","additionalProperties":false,"required":["kind"],"properties":{"kind":{"const":"current_sender"}}},` +
	`{"type":"object","additionalProperties":false,"required":["kind"],"properties":{"kind":{"const":"current_chat"}}},` +
	`{"type":"object","additionalProperties":false,"required":["kind","value"],"properties":{"kind":{"enum":["email","open_id","user_id","union_id","open_chat_id","group_id","app_id"]},"value":{"type":"string","minLength":1,"maxLength":512}}}` +
	`]}`

var codeLanguageSchema = `{"enum":["plain_text","abap","ada","apache","apex","assembly","bash","csharp","cpp","c","cobol","css","coffeescript","d","dart","delphi","django","dockerfile","erlang","fortran","foxpro","go","groovy","html","htmlbars","http","haskell","json","java","javascript","julia","kotlin","latex","lisp","logo","lua","matlab","makefile","markdown","nginx","objective_c","openedge_abl","php","perl","postscript","powershell","prolog","protobuf","python","r","rpg","ruby","rust","sas","scss","sql","scala","scheme","scratch","shell","swift","thrift","typescript","vbscript","visual_basic","xml","yaml","cmake","diff","gherkin","graphql","opengl_shading_language","properties","solidity","toml"]}`

var blockBackgroundColorSchema = `{"enum":["light_gray","light_red","light_orange","light_yellow","light_green","light_blue","light_purple","pale_gray","dark_gray","dark_red","dark_orange","dark_yellow","dark_green","dark_blue","dark_purple"]}`

func s13Description(use, doNotUse, prerequisites, returns string) string {
	return "Use when " + use + ". Do not use " + doNotUse + ". Prerequisites: " + prerequisites + ". Returns: " + returns + "."
}

func s13Tool(name, description, schema string) DynamicTool {
	return DynamicTool{Name: name, Namespace: "feishu", Description: description, InputSchema: json.RawMessage(schema)}
}

func s13DocumentTools() []DynamicTool {
	return []DynamicTool{
		s13Tool("doc_info_get", s13Description("you need a docx title, owner, canonical URL, or current revision", "for reading block content; use doc_blocks_list or doc_block_get", "provide an accessible docx URL", "a document object with revision_id and owner metadata"),
			`{"type":"object","additionalProperties":false,"required":["document_url"],"properties":{`+documentURLProperty+`}}`),
		s13Tool("doc_blocks_list", s13Description("you need a bounded page of a docx block tree", "for plain-text reading; use doc_read", "start with document_url; for a continuation reuse page_token and at_revision_id from the prior page", "blocks, revision_id, and an exact next_action when more data exists"),
			`{"oneOf":[{"type":"object","additionalProperties":false,"required":["document_url"],"properties":{`+documentURLProperty+`,`+pageSizeProperty+`}},{"type":"object","additionalProperties":false,"required":["document_url","page_token","at_revision_id"],"properties":{`+documentURLProperty+`,`+pageTokenProperty+`,`+atRevisionProperty+`,`+pageSizeProperty+`}}]}`),
		s13Tool("doc_block_get", s13Description("you need one block at an already selected document revision", "for discovering block IDs; use doc_blocks_list", "reuse document_url, block_id, and at_revision_id from doc_blocks_list", "the safe block projection and the same revision_id"),
			`{"type":"object","additionalProperties":false,"required":["document_url","block_id","at_revision_id"],"properties":{`+documentURLProperty+`,`+blockIDProperty+`,`+atRevisionProperty+`}}`),
		s13Tool("doc_content_insert", s13Description("you need to insert Markdown structure into an existing docx", "for inserting images or files; use doc_media_insert", "call doc_blocks_list to obtain expected_revision_id and placement block IDs", "inserted block IDs and the new revision_id"),
			`{"type":"object","additionalProperties":false,"required":["document_url","expected_revision_id","placement","source"],"properties":{`+documentURLProperty+`,`+revisionProperty+`,"placement":`+placementSchema+`,"source":`+markdownSourceSchema+`}}`),
		s13Tool("doc_block_text_replace", s13Description("you need to replace all text in one text-like block", "for block style changes; use doc_block_text_style_update", "call doc_blocks_list or doc_block_get for block_id and expected_revision_id", "the updated block and new revision_id"),
			`{"type":"object","additionalProperties":false,"required":["document_url","block_id","expected_revision_id","text"],"properties":{`+documentURLProperty+`,`+blockIDProperty+`,`+revisionProperty+`,"text":{"type":"string","maxLength":20000}}}`),
		s13Tool("doc_block_text_style_update", s13Description("you need to change supported block-level text style", "for replacing text; use doc_block_text_replace", "call doc_block_get for the block type and expected_revision_id", "the updated block and new revision_id"),
			`{"type":"object","additionalProperties":false,"required":["document_url","block_id","expected_revision_id","style"],"properties":{`+documentURLProperty+`,`+blockIDProperty+`,`+revisionProperty+`,"style":{"type":"object","additionalProperties":false,"minProperties":1,"properties":{"align":{"enum":["left","center","right"]},"done":{"type":"boolean"},"folded":{"type":"boolean"},"code_language":`+codeLanguageSchema+`,"wrap":{"type":"boolean"},"background_color":`+blockBackgroundColorSchema+`,"indentation_level":{"enum":["none","one_level"]},"sequence":{"type":"string","pattern":"^(auto|[1-9][0-9]*)$","maxLength":32}}}}}`),
		s13Tool("doc_table_update", s13Description("you need a supported table property, row, column, merge, or unmerge change", "for editing cell text directly; select the cell block and use a text tool", "call doc_block_get for a table block and expected_revision_id", "affected block IDs and new revision_id"),
			`{"type":"object","additionalProperties":false,"required":["document_url","block_id","expected_revision_id","change"],"properties":{`+documentURLProperty+`,`+blockIDProperty+`,`+revisionProperty+`,"change":{"oneOf":[`+
				`{"type":"object","additionalProperties":false,"required":["operation"],"minProperties":2,"properties":{"operation":{"const":"update_properties"},"column_width":{"type":"integer","minimum":1,"maximum":2000},"column_index":{"type":"integer","minimum":0},"header_row":{"type":"boolean"},"header_column":{"type":"boolean"}},"dependentRequired":{"column_width":["column_index"]}},`+
				`{"type":"object","additionalProperties":false,"required":["operation","row_index"],"properties":{"operation":{"const":"insert_row"},"row_index":{"type":"integer","minimum":0}}},`+
				`{"type":"object","additionalProperties":false,"required":["operation","start","end"],"properties":{"operation":{"const":"delete_rows"},"start":{"type":"integer","minimum":0},"end":{"type":"integer","minimum":1}}},`+
				`{"type":"object","additionalProperties":false,"required":["operation","column_index"],"properties":{"operation":{"const":"insert_column"},"column_index":{"type":"integer","minimum":0}}},`+
				`{"type":"object","additionalProperties":false,"required":["operation","start","end"],"properties":{"operation":{"const":"delete_columns"},"start":{"type":"integer","minimum":0},"end":{"type":"integer","minimum":1}}},`+
				`{"type":"object","additionalProperties":false,"required":["operation","start_row","start_column","end_row","end_column"],"properties":{"operation":{"const":"merge_cells"},"start_row":{"type":"integer","minimum":0},"start_column":{"type":"integer","minimum":0},"end_row":{"type":"integer","minimum":0},"end_column":{"type":"integer","minimum":0}}},`+
				`{"type":"object","additionalProperties":false,"required":["operation","row","column"],"properties":{"operation":{"const":"unmerge_cells"},"row":{"type":"integer","minimum":0},"column":{"type":"integer","minimum":0}}}`+
				`]}}}`),
		s13Tool("doc_grid_update", s13Description("you need to insert, delete, or resize columns in a grid block", "for table operations; use doc_table_update", "call doc_block_get for a grid block and expected_revision_id", "affected block IDs and new revision_id"),
			`{"type":"object","additionalProperties":false,"required":["document_url","block_id","expected_revision_id","change"],"properties":{`+documentURLProperty+`,`+blockIDProperty+`,`+revisionProperty+`,"change":{"oneOf":[`+
				`{"type":"object","additionalProperties":false,"required":["operation","position"],"properties":{"operation":{"const":"insert_column"},"position":{"const":"end"}}},`+
				`{"type":"object","additionalProperties":false,"required":["operation","position","after_column"],"properties":{"operation":{"const":"insert_column"},"position":{"const":"after"},"after_column":{"type":"integer","minimum":0}}},`+
				`{"type":"object","additionalProperties":false,"required":["operation","column_index"],"properties":{"operation":{"const":"delete_column"},"column_index":{"type":"integer","minimum":0}}},`+
				`{"type":"object","additionalProperties":false,"required":["operation","width_ratios"],"properties":{"operation":{"const":"set_width_ratios"},"width_ratios":{"type":"array","minItems":1,"maxItems":10,"items":{"type":"integer","minimum":1}}}}`+
				`]}}}`),
		s13Tool("doc_task_update", s13Description("you need to bind or fold a task block", "for todo text or completion style; use a text/style tool", "call doc_block_get for a task block and expected_revision_id", "the updated task block and new revision_id"),
			`{"type":"object","additionalProperties":false,"required":["document_url","block_id","expected_revision_id","change"],"properties":{`+documentURLProperty+`,`+blockIDProperty+`,`+revisionProperty+`,"change":{"type":"object","additionalProperties":false,"minProperties":1,"properties":{"task_id":{"type":"string","minLength":1,"maxLength":256},"folded":{"type":"boolean"}}}}}`),
		s13Tool("doc_blocks_delete", s13Description("the user explicitly asks to delete selected blocks and you must preview or apply that exact deletion", "for deleting an entire document", "call doc_blocks_list for block_ids and expected_revision_id; apply only an unexpired token from this tool in the same turn", "a preview token or deleted block IDs with new revision_id"),
			previewApplySchema(`"document_url","block_ids","expected_revision_id"`, documentURLProperty+`,"block_ids":{"type":"array","minItems":1,"maxItems":100,"uniqueItems":true,"items":{"type":"string","minLength":1,"maxLength":256}},`+revisionProperty)),
		s13Tool("doc_media_insert", s13Description("you need to insert one local image or attachment into an existing docx", "for replacing an existing media block; use doc_media_replace", "call doc_blocks_list for expected_revision_id and placement; pass an absolute local regular file path", "the media block ID, media token, stage, and new revision_id"), mediaInsertSchema()),
		s13Tool("doc_media_replace", s13Description("you need to replace the bytes referenced by an existing image or file block", "for adding a new media block; use doc_media_insert", "call doc_block_get for block_id and expected_revision_id; pass a matching kind and absolute local regular file path", "the preserved media block ID, new media token, stage, and revision_id"), mediaReplaceSchema()),
		s13Tool("doc_comments_list", s13Description("you need whole-document comments and reply summaries", "for editing or deleting historical comments", "provide an accessible docx URL and reuse page_token for later pages", "comments and an exact next_action when more data exists"),
			`{"oneOf":[{"type":"object","additionalProperties":false,"required":["document_url"],"properties":{`+documentURLProperty+`,`+pageSizeProperty+`,"include_solved":{"type":"boolean","default":true}}},{"type":"object","additionalProperties":false,"required":["document_url","page_token"],"properties":{`+documentURLProperty+`,`+pageTokenProperty+`,`+pageSizeProperty+`,"include_solved":{"type":"boolean","default":true}}}]}`),
		s13Tool("doc_comment_create", s13Description("you need to add a whole-document plain-text comment", "for block-anchored comments or rewriting comment history", "provide an accessible docx URL with comment permission", "the new comment_id and read-back state"),
			`{"type":"object","additionalProperties":false,"required":["document_url","content"],"properties":{`+documentURLProperty+`,"content":{"type":"string","minLength":1,"maxLength":5000}}}`),
		s13Tool("doc_comment_reply", s13Description("you need to reply to an existing comment whose Feishu comment section accepts additional replies", "for whole-document comments created by doc_comment_create, which Feishu may reject with 1069302; create another top-level comment instead", "obtain comment_id from doc_comments_list and only retry when the target is known to allow replies", "the new reply_id and read-back state, or an explicit unsupported-section error"),
			`{"type":"object","additionalProperties":false,"required":["document_url","comment_id","content"],"properties":{`+documentURLProperty+`,"comment_id":{"type":"string","minLength":1,"maxLength":256},"content":{"type":"string","minLength":1,"maxLength":5000}}}`),
		s13Tool("doc_comment_resolve", s13Description("you need to resolve or reopen an existing comment", "for deleting or modifying comment text", "obtain comment_id and current state from doc_comments_list", "resolved or already_in_state after read-back"),
			`{"type":"object","additionalProperties":false,"required":["document_url","comment_id","resolved"],"properties":{`+documentURLProperty+`,"comment_id":{"type":"string","minLength":1,"maxLength":256},"resolved":{"type":"boolean"}}}`),
		s13Tool("doc_permissions_get", s13Description("you need current App view/edit/share authorization, owner, public settings, or collaborator count", "for changing any permission", "provide an accessible docx URL", "auth, owner, public_setting, collaborator_count, and current revision_id"),
			`{"type":"object","additionalProperties":false,"required":["document_url"],"properties":{`+documentURLProperty+`}}`),
		s13Tool("doc_collaborators_list", s13Description("you need collaborator targets that can be copied into a later permission change", "for changing permissions directly", "provide document_url; reuse the opaque page_token exactly for later local pages", "bounded collaborators and an exact next_action when more data exists"),
			`{"oneOf":[{"type":"object","additionalProperties":false,"required":["document_url"],"properties":{`+documentURLProperty+`,`+pageSizeProperty+`}},{"type":"object","additionalProperties":false,"required":["document_url","page_token"],"properties":{`+documentURLProperty+`,`+pageTokenProperty+`,`+pageSizeProperty+`}}]}`),
		s13Tool("doc_collaborator_add", s13Description("the user explicitly asks to add one collaborator and you must preview or apply that exact grant", "for modifying an existing collaborator", "use current_sender/current_chat or copy a target from doc_collaborators_list; apply only this tool's same-turn token", "a before/after preview or the added collaborator after read-back"), collaboratorMutationSchema(true)),
		s13Tool("doc_collaborator_update", s13Description("the user explicitly asks to change one collaborator permission and you must preview or apply it", "for adding or removing a collaborator", "copy target from doc_collaborators_list and apply only this tool's same-turn token", "a before/after preview or the updated collaborator after read-back"), collaboratorMutationSchema(true)),
		s13Tool("doc_collaborator_remove", s13Description("the user explicitly asks to remove one collaborator and you must preview or apply it", "for changing the owner or removing the current App", "copy target from doc_collaborators_list and apply only this tool's same-turn token", "a before/after preview or the removed target after read-back"), collaboratorMutationSchema(false)),
		s13Tool("doc_public_access_set", s13Description("the user explicitly asks to change link access and you must preview or apply that exact mode", "for collaborator-specific permission changes", "call doc_permissions_get first and apply only this tool's same-turn token after explicit user approval", "a before/after preview or strictly read-back public settings"),
			previewApplySchema(`"document_url","access_mode"`, documentURLProperty+`,"access_mode":{"enum":["closed","tenant_readable","tenant_editable","anyone_readable","anyone_editable"]}`)),
		s13Tool("doc_export_start", s13Description("you need to start one asynchronous export of a docx", "for checking or downloading an existing export; use doc_export_get", "provide an accessible docx URL and a supported format", "one export_ticket, pending status, and exact doc_export_get next_action"),
			`{"type":"object","additionalProperties":false,"required":["document_url","format"],"properties":{`+documentURLProperty+`,"format":{"enum":["docx","pdf"]},"file_name":{"type":"string","minLength":1,"maxLength":255}}}`),
		s13Tool("doc_export_get", s13Description("you need to continue the exact export task returned by doc_export_start", "for creating another export task", "reuse export_ticket unchanged from doc_export_start or a previous pending result", "pending with the same next_action, or a completed local file path, size, and SHA-256"),
			`{"type":"object","additionalProperties":false,"required":["export_ticket"],"properties":{"export_ticket":{"type":"string","minLength":1,"maxLength":2048}}}`),
	}
}

func previewApplySchema(previewRequired, previewProperties string) string {
	return `{"oneOf":[` +
		`{"type":"object","additionalProperties":false,"required":["mode",` + previewRequired + `],"properties":{"mode":{"const":"preview"},` + previewProperties + `}},` +
		`{"type":"object","additionalProperties":false,"required":["mode","confirmation_token"],"properties":{"mode":{"const":"apply"},"confirmation_token":{"type":"string","minLength":1,"maxLength":8192}}}` +
		`]}`
}

func collaboratorMutationSchema(withPermission bool) string {
	required := `"document_url","target"`
	properties := documentURLProperty + `,"target":` + collaboratorTargetSchema
	if withPermission {
		required += `,"perm"`
		properties += `,"perm":{"enum":["view","edit","full_access"]}`
	}
	return previewApplySchema(required, properties)
}

func mediaInsertSchema() string {
	common := documentURLProperty + `,` + revisionProperty + `,"placement":` + placementSchema + `,"file_path":{"type":"string","minLength":1,"maxLength":4096,"pattern":"^/"}`
	return `{"oneOf":[` +
		`{"type":"object","additionalProperties":false,"required":["document_url","expected_revision_id","placement","kind","file_path"],"properties":{` + common + `,"kind":{"const":"image"},"caption":{"type":"string","maxLength":1000},"align":{"enum":["left","center","right"]},"scale":{"type":"number","exclusiveMinimum":0,"maximum":10}}},` +
		`{"type":"object","additionalProperties":false,"required":["document_url","expected_revision_id","placement","kind","file_path"],"properties":{` + common + `,"kind":{"const":"file"},"display_name":{"type":"string","minLength":1,"maxLength":250}}}` +
		`]}`
}

func mediaReplaceSchema() string {
	common := documentURLProperty + `,` + blockIDProperty + `,` + revisionProperty + `,"file_path":{"type":"string","minLength":1,"maxLength":4096,"pattern":"^/"}`
	return `{"oneOf":[` +
		`{"type":"object","additionalProperties":false,"required":["document_url","block_id","expected_revision_id","kind","file_path"],"properties":{` + common + `,"kind":{"const":"image"},"caption":{"type":"string","maxLength":1000},"align":{"enum":["left","center","right"]},"scale":{"type":"number","exclusiveMinimum":0,"maximum":10}}},` +
		`{"type":"object","additionalProperties":false,"required":["document_url","block_id","expected_revision_id","kind","file_path"],"properties":{` + common + `,"kind":{"const":"file"}}}` +
		`]}`
}

// S13FeishuDynamicTools returns the 28 Feishu tools without exposing disabled
// schedule capabilities. Existing S05 definitions are reused byte-for-byte.
func S13FeishuDynamicTools() []DynamicTool {
	tools := append([]DynamicTool(nil), FeishuDynamicTools()...)
	return append(tools, s13DocumentTools()...)
}

func FeishuDynamicTools() []DynamicTool {
	return []DynamicTool{
		{Name: "message_send_current_channel", Namespace: "feishu", Description: "Send plain text to the current Feishu conversation.", InputSchema: json.RawMessage(`{"type":"object","additionalProperties":false,"required":["text"],"properties":{"text":{"type":"string","minLength":1,"maxLength":10000}}}`)},
		{Name: "file_upload_and_send_current_channel", Namespace: "feishu", Description: "Upload an ordinary local file and send it to the current Feishu conversation. Supported image files are sent as native Feishu images; other files are sent as attachments. Pass file_path as an absolute path.", InputSchema: json.RawMessage(`{"type":"object","additionalProperties":false,"required":["file_path"],"properties":{"file_path":{"type":"string","minLength":1},"display_name":{"type":"string","minLength":1,"maxLength":255}}}`)},
		{Name: "doc_create_and_announce", Namespace: "feishu", Description: "Create a Feishu document from any local UTF-8 Markdown file and announce it in the current conversation. Pass markdown_ref as an absolute path.", InputSchema: json.RawMessage(`{"type":"object","additionalProperties":false,"required":["markdown_ref"],"properties":{"markdown_ref":{"type":"string","minLength":1},"title":{"type":"string","minLength":1,"maxLength":800}}}`)},
		{Name: "doc_read", Namespace: "feishu", Description: "Read the plain-text content of a Feishu docx URL using the current Feishu App authorization. Pass document_url as the full https docx URL.", InputSchema: json.RawMessage(`{"type":"object","additionalProperties":false,"required":["document_url"],"properties":{"document_url":{"type":"string","minLength":1}}}`)},
	}
}
