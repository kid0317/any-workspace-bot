CREATE TABLE IF NOT EXISTS apps (
  id CHAR(36) PRIMARY KEY,
  name VARCHAR(128) NOT NULL,
  feishu_app_id VARCHAR(64) NOT NULL,
  feishu_app_secret VARCHAR(256) NOT NULL,
  workspace_dir VARCHAR(1024) NOT NULL,
  workspace_mode VARCHAR(16) NOT NULL,
  model VARCHAR(128) NOT NULL,
  reasoning_effort VARCHAR(32) NOT NULL,
  group_message_trigger_mode ENUM('all','mention_only') NOT NULL,
  enabled BOOLEAN NOT NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  UNIQUE KEY uk_apps_name (name),
  UNIQUE KEY uk_apps_feishu_app_id (feishu_app_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
