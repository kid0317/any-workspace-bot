package toolcatalog

import "encoding/json"

const (
	ScheduleToolListOwn = "schedule.list_own"
	ScheduleToolCreate  = "schedule.create"
	ScheduleToolUpdate  = "schedule.update"
)

// ScheduleDynamicTools exposes ownerless arguments. App, channel, actor,
// workspace and execution profile always come from the bound product Run.
func ScheduleDynamicTools() []DynamicTool {
	return []DynamicTool{
		{
			Name:        "list_own",
			Namespace:   "schedule",
			Description: "List scheduled tasks owned by the current App, channel, and sender. Reuse next_cursor for another bounded page.",
			InputSchema: json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"page_size":{"type":"integer","minimum":1,"maximum":100,"default":50},"cursor":{"type":"string","minLength":1,"maxLength":2048}}}`),
		},
		{
			Name:        "create",
			Namespace:   "schedule",
			Description: "Create a five-field Cron Prompt or Script for the current App, channel, sender, workspace, and execution profile.",
			InputSchema: json.RawMessage(`{"oneOf":[{"type":"object","additionalProperties":false,"required":["kind","cron_expression","prompt"],"properties":{"kind":{"const":"prompt"},"cron_expression":{"type":"string","minLength":1,"maxLength":128},"timezone":{"type":"string","minLength":1,"maxLength":64,"default":"Asia/Shanghai"},"prompt":{"type":"string","minLength":1,"maxLength":200000},"silent":{"type":"boolean","default":false}}},{"type":"object","additionalProperties":false,"required":["kind","cron_expression","command"],"properties":{"kind":{"const":"script"},"cron_expression":{"type":"string","minLength":1,"maxLength":128},"timezone":{"type":"string","minLength":1,"maxLength":64,"default":"Asia/Shanghai"},"command":{"type":"string","minLength":1,"maxLength":200000},"silent":{"type":"boolean","default":false}}}]}`),
		},
		{
			Name:        "update",
			Namespace:   "schedule",
			Description: "Update one owned scheduled task with version compare-and-swap. Set enabled false to disable it; refresh_snapshot explicitly adopts the current Run profile and workspace.",
			InputSchema: json.RawMessage(`{"type":"object","additionalProperties":false,"required":["task_id","expected_version"],"minProperties":3,"properties":{"task_id":{"type":"string","minLength":1,"maxLength":64},"expected_version":{"type":"integer","minimum":1},"cron_expression":{"type":"string","minLength":1,"maxLength":128},"timezone":{"type":"string","minLength":1,"maxLength":64},"payload":{"type":"string","minLength":1,"maxLength":200000},"silent":{"type":"boolean"},"enabled":{"type":"boolean"},"refresh_snapshot":{"type":"boolean"}}}`),
		},
	}
}
