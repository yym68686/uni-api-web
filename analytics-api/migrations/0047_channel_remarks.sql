CREATE TABLE IF NOT EXISTS console_channel_remarks (
 source_id TEXT NOT NULL REFERENCES console_sources(id) ON DELETE CASCADE,
 provider TEXT NOT NULL,
 remark TEXT NOT NULL CHECK (char_length(remark) <= 1000),
 revision BIGINT NOT NULL CHECK (revision > 0),
 PRIMARY KEY (source_id, provider)
);
