ALTER TABLE awb_tool_actions ADD COLUMN arguments_json JSON NULL;
CREATE INDEX idx_messages_history ON messages (created_at,id);
CREATE INDEX idx_messages_channel_history ON messages (chat_group_id,created_at,id);
CREATE INDEX idx_history_runs_app ON awb_runs (app_id,created_at,id);
CREATE INDEX idx_history_actions_run ON awb_tool_actions (run_id,created_at,id);
CREATE INDEX idx_history_schedule_runs ON scheduled_task_runs (scheduled_for,id);
