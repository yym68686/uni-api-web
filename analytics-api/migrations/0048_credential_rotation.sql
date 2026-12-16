CREATE TABLE IF NOT EXISTS console_credential_policies (
 source_id text PRIMARY KEY REFERENCES console_sources(id) ON DELETE RESTRICT,
 target text NOT NULL, policy jsonb NOT NULL, updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS console_credential_reports (
 source_id text NOT NULL REFERENCES console_sources(id) ON DELETE CASCADE,
 boot_id text NOT NULL, report jsonb NOT NULL, seen_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(source_id, boot_id)
);
CREATE TABLE IF NOT EXISTS console_credential_rotations (
 source_id text NOT NULL REFERENCES console_sources(id) ON DELETE RESTRICT,
 operation_id text NOT NULL, channel_id text NOT NULL, caller_id text NOT NULL,
 receipt jsonb NOT NULL, finished boolean NOT NULL DEFAULT false, created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY (source_id,operation_id)
);
CREATE UNIQUE INDEX IF NOT EXISTS console_one_channel_rotation ON console_credential_rotations (source_id,channel_id) WHERE NOT finished;
CREATE INDEX IF NOT EXISTS console_open_caller_rotation ON console_credential_rotations (source_id,caller_id) WHERE NOT finished;
CREATE TABLE IF NOT EXISTS console_credential_events (
 source_id text NOT NULL, operation_id text NOT NULL, seq bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 state text NOT NULL, actor text NOT NULL, recorded_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS console_credential_consumers (
 source_id text NOT NULL REFERENCES console_sources(id) ON DELETE CASCADE,
 channel_id text NOT NULL, worker text NOT NULL, active_id text NOT NULL,
 generation bigint NOT NULL, sent_at bigint NOT NULL, seen_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (source_id,channel_id,worker)
);
