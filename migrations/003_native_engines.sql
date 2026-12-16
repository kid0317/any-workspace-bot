ALTER TABLE awb_sessions ADD COLUMN state_store_ref VARCHAR(2048) NOT NULL DEFAULT '';
ALTER TABLE awb_runs ADD COLUMN native_execution_json JSON NULL;
ALTER TABLE chat_groups ADD COLUMN control_state VARCHAR(32) NOT NULL DEFAULT 'open';
ALTER TABLE chat_groups ADD COLUMN control_run_id CHAR(36) NULL;
