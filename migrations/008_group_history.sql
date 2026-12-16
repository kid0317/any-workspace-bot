ALTER TABLE messages ADD COLUMN ingest_seq BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
 ADD UNIQUE KEY uk_messages_ingest_seq (ingest_seq),
 ADD KEY idx_messages_channel_seq (chat_group_id,ingest_seq);
ALTER TABLE chat_groups ADD COLUMN history_started_seq BIGINT UNSIGNED NOT NULL DEFAULT 0;
ALTER TABLE awb_runs ADD COLUMN group_history_json JSON NULL;
UPDATE chat_groups c SET history_started_seq=COALESCE((SELECT MAX(m.ingest_seq) FROM messages m WHERE m.chat_group_id=c.id),0);
