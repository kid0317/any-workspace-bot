SET @s11_schema := DATABASE();

SET @s11_sql := (
  SELECT IF(COUNT(*) = 0,
    'ALTER TABLE apps ADD COLUMN group_message_trigger_mode ENUM(''all'',''mention_only'') NOT NULL DEFAULT ''all'' AFTER enabled',
    'SELECT 1')
  FROM information_schema.columns
  WHERE table_schema = @s11_schema AND table_name = 'apps' AND column_name = 'group_message_trigger_mode'
);
PREPARE s11_app_trigger_mode FROM @s11_sql;
EXECUTE s11_app_trigger_mode;
DEALLOCATE PREPARE s11_app_trigger_mode;

SET @s11_sql := (
  SELECT IF(COUNT(*) = 0,
    'ALTER TABLE messages ADD COLUMN sender_type VARCHAR(16) NULL AFTER sender_open_id',
    'SELECT 1')
  FROM information_schema.columns
  WHERE table_schema = @s11_schema AND table_name = 'messages' AND column_name = 'sender_type'
);
PREPARE s11_sender_type FROM @s11_sql;
EXECUTE s11_sender_type;
DEALLOCATE PREPARE s11_sender_type;

SET @s11_sql := (
  SELECT IF(COUNT(*) = 0,
    'ALTER TABLE messages ADD COLUMN feishu_message_create_time_ms BIGINT UNSIGNED NULL AFTER feishu_user_message_id',
    'SELECT 1')
  FROM information_schema.columns
  WHERE table_schema = @s11_schema AND table_name = 'messages' AND column_name = 'feishu_message_create_time_ms'
);
PREPARE s11_message_create_time FROM @s11_sql;
EXECUTE s11_message_create_time;
DEALLOCATE PREPARE s11_message_create_time;

SET @s11_sql := (
  SELECT IF(COUNT(*) = 0,
    'ALTER TABLE messages ADD COLUMN agent_trigger_reason VARCHAR(32) NULL AFTER command_reply_outcome',
    'SELECT 1')
  FROM information_schema.columns
  WHERE table_schema = @s11_schema AND table_name = 'messages' AND column_name = 'agent_trigger_reason'
);
PREPARE s11_trigger_reason FROM @s11_sql;
EXECUTE s11_trigger_reason;
DEALLOCATE PREPARE s11_trigger_reason;

SET @s11_sql := (
  SELECT IF(COUNT(*) = 0,
    'ALTER TABLE messages ADD COLUMN agent_turn_id VARCHAR(128) NULL AFTER agent_trigger_reason',
    'SELECT 1')
  FROM information_schema.columns
  WHERE table_schema = @s11_schema AND table_name = 'messages' AND column_name = 'agent_turn_id'
);
PREPARE s11_turn_id FROM @s11_sql;
EXECUTE s11_turn_id;
DEALLOCATE PREPARE s11_turn_id;

SET @s11_sql := (
  SELECT IF(COUNT(*) = 0,
    'ALTER TABLE messages ADD COLUMN agent_turn_started_at DATETIME(3) NULL AFTER agent_turn_id',
    'SELECT 1')
  FROM information_schema.columns
  WHERE table_schema = @s11_schema AND table_name = 'messages' AND column_name = 'agent_turn_started_at'
);
PREPARE s11_turn_started_at FROM @s11_sql;
EXECUTE s11_turn_started_at;
DEALLOCATE PREPARE s11_turn_started_at;

SET @s11_sql := (
  SELECT IF(COUNT(*) = 0,
    'ALTER TABLE messages ADD KEY idx_messages_group_history (chat_group_id, feishu_message_create_time_ms, received_at, id)',
    'SELECT 1')
  FROM information_schema.statistics
  WHERE table_schema = @s11_schema AND table_name = 'messages' AND index_name = 'idx_messages_group_history'
);
PREPARE s11_group_history_index FROM @s11_sql;
EXECUTE s11_group_history_index;
DEALLOCATE PREPARE s11_group_history_index;

SET @s11_sql := (
  SELECT IF(COUNT(*) = 0,
    'ALTER TABLE messages ADD KEY idx_messages_self_mention_turn (chat_group_id, agent_trigger_reason, agent_turn_started_at, feishu_message_create_time_ms, received_at, id)',
    'SELECT 1')
  FROM information_schema.statistics
  WHERE table_schema = @s11_schema AND table_name = 'messages' AND index_name = 'idx_messages_self_mention_turn'
);
PREPARE s11_turn_boundary_index FROM @s11_sql;
EXECUTE s11_turn_boundary_index;
DEALLOCATE PREPARE s11_turn_boundary_index;
