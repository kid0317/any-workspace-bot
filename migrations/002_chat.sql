CREATE TABLE IF NOT EXISTS chat_groups (
  id CHAR(36) PRIMARY KEY,
  app_id CHAR(36) NOT NULL,
  chat_type VARCHAR(16) NOT NULL,
  chat_id VARCHAR(128) NOT NULL,
  codex_thread_id VARCHAR(128) NULL,
  active_session_id CHAR(36) NULL,
  last_message_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  CONSTRAINT fk_chat_groups_app FOREIGN KEY (app_id) REFERENCES apps(id),
  UNIQUE KEY uk_chat_groups_app_chat (app_id, chat_type, chat_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE IF NOT EXISTS messages (
  id CHAR(36) PRIMARY KEY,
  trace_id CHAR(32) NOT NULL,
  chat_group_id CHAR(36) NOT NULL,
  feishu_event_id VARCHAR(128) NOT NULL,
  feishu_user_message_id VARCHAR(128) NOT NULL,
  feishu_bot_message_id VARCHAR(128) NULL,
  sender_open_id VARCHAR(128) NULL,
  user_content MEDIUMTEXT NOT NULL,
  assistant_content MEDIUMTEXT NULL,
  status VARCHAR(16) NOT NULL,
  error_code VARCHAR(64) NULL,
  duration_ms BIGINT UNSIGNED NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  completed_at DATETIME(3) NULL,
  CONSTRAINT fk_messages_chat_group FOREIGN KEY (chat_group_id) REFERENCES chat_groups(id),
  UNIQUE KEY uk_messages_trace_id (trace_id),
  UNIQUE KEY uk_messages_event (chat_group_id, feishu_event_id),
  UNIQUE KEY uk_messages_user_message (chat_group_id, feishu_user_message_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE IF NOT EXISTS awb_receipts (
  app_id CHAR(36) NOT NULL,
  feishu_message_id VARCHAR(128) NOT NULL,
  message_id CHAR(36) NOT NULL,
  received_at DATETIME(3) NOT NULL,
  feishu_created_at DATETIME(3) NULL,
  kind VARCHAR(32) NOT NULL,
  command_kind VARCHAR(32) NOT NULL DEFAULT '',
  decision VARCHAR(32) NOT NULL DEFAULT 'received',
  state VARCHAR(32) NOT NULL DEFAULT 'received',
  reason VARCHAR(64) NOT NULL DEFAULT '',
  run_id CHAR(36) NULL,
  effect_state VARCHAR(32) NOT NULL DEFAULT 'pending',
  reply_state VARCHAR(32) NOT NULL DEFAULT 'not_sent',
  reply_message_id VARCHAR(128) NOT NULL DEFAULT '',
  PRIMARY KEY (app_id, feishu_message_id),
  UNIQUE KEY uk_awb_receipt_message (message_id),
  KEY idx_awb_receipt_state (state, received_at),
  KEY idx_awb_receipt_run (run_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE IF NOT EXISTS awb_sessions (
  id CHAR(36) PRIMARY KEY,
  app_id CHAR(36) NOT NULL,
  channel_id CHAR(36) NOT NULL,
  workspace_dir VARCHAR(1024) NOT NULL,
  profile_json JSON NOT NULL,
  engine VARCHAR(32) NOT NULL,
  native_id VARCHAR(128) NOT NULL,
  state VARCHAR(32) NOT NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  KEY idx_awb_session_channel (channel_id, created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE IF NOT EXISTS awb_runs (
  id CHAR(36) PRIMARY KEY,
  session_id CHAR(36) NOT NULL,
  channel_id CHAR(36) NOT NULL,
  app_id CHAR(36) NOT NULL,
  state VARCHAR(32) NOT NULL,
  error_code VARCHAR(64) NOT NULL DEFAULT '',
  profile_json JSON NOT NULL,
  input_message_ids JSON NOT NULL,
  final_text MEDIUMTEXT NOT NULL,
  usage_json JSON NULL,
  delivery_state VARCHAR(32) NOT NULL DEFAULT 'pending',
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  started_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  KEY idx_awb_run_channel (channel_id, created_at, id),
  KEY idx_awb_run_session (session_id, created_at, id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE IF NOT EXISTS awb_delivery_slots (
  run_id CHAR(36) NOT NULL,
  kind VARCHAR(32) NOT NULL,
  segment INT NOT NULL,
  state VARCHAR(32) NOT NULL,
  feishu_message_id VARCHAR(128) NOT NULL DEFAULT '',
  error_code VARCHAR(64) NOT NULL DEFAULT '',
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (run_id, kind, segment)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
