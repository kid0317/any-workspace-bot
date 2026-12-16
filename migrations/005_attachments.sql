ALTER TABLE messages ADD COLUMN input_parts_json JSON NULL;

CREATE TABLE awb_attachments (
 id CHAR(36) PRIMARY KEY,
 message_id CHAR(36) NOT NULL,
 ordinal INT NOT NULL,
 kind VARCHAR(16) NOT NULL,
 original_name VARCHAR(512) NOT NULL DEFAULT '',
 mime_type VARCHAR(128) NOT NULL DEFAULT '',
 size_bytes BIGINT NOT NULL DEFAULT 0,
 sha256 CHAR(64) NOT NULL DEFAULT '',
 resource_ref_enc BLOB NOT NULL,
 resource_key_version INT NOT NULL,
 workspace_dir VARCHAR(1024) NOT NULL,
 local_relpath VARCHAR(1024) NOT NULL DEFAULT '',
 state VARCHAR(16) NOT NULL DEFAULT 'staged',
 error_code VARCHAR(64) NOT NULL DEFAULT '',
 expires_at DATETIME(3) NOT NULL,
 created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
 updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
 CONSTRAINT fk_awb_attachment_message FOREIGN KEY (message_id) REFERENCES messages(id),
 UNIQUE KEY uk_awb_attachment_message (message_id,ordinal),
 KEY idx_awb_attachment_expiry (state,expires_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
