ALTER TABLE chat_groups
 ADD COLUMN agent_profile_json JSON NULL,
 ADD COLUMN profile_version BIGINT UNSIGNED NOT NULL DEFAULT 0;
