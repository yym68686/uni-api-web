-- Only the authenticated configuration response contains candidate material.
CREATE TABLE IF NOT EXISTS console_upstream_policies (
 source_id text PRIMARY KEY REFERENCES console_sources(id) ON DELETE RESTRICT,
 generation bigint NOT NULL DEFAULT 0,
 aliases jsonb NOT NULL DEFAULT '{}',
 retired jsonb NOT NULL DEFAULT '[]'
);
CREATE TABLE IF NOT EXISTS console_upstream_rotations (
 operation_id text PRIMARY KEY,
 source_id text NOT NULL REFERENCES console_sources(id) ON DELETE RESTRICT,
 owner text NOT NULL, account_id text NOT NULL, group_id bigint NOT NULL,
 stage text NOT NULL, task jsonb NOT NULL,
 encrypted_candidate text NOT NULL DEFAULT '',
 finished boolean NOT NULL DEFAULT false,
 next_run timestamptz NOT NULL DEFAULT now(),
 created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS console_upstream_one_source ON console_upstream_rotations(source_id) WHERE NOT finished AND stage<>'awaiting_external';
CREATE UNIQUE INDEX IF NOT EXISTS console_upstream_one_account ON console_upstream_rotations(account_id) WHERE NOT finished AND account_id<>'' AND stage<>'awaiting_external';
CREATE INDEX IF NOT EXISTS console_upstream_due ON console_upstream_rotations(next_run) WHERE NOT finished;
CREATE TABLE IF NOT EXISTS console_upstream_history (
 account_id text NOT NULL, group_id bigint NOT NULL, site text NOT NULL,
 remote_key_id bigint NOT NULL, key_hash text NOT NULL, logical_id text NOT NULL,
 operation_id text NOT NULL, recorded_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (account_id,remote_key_id), UNIQUE(account_id,key_hash)
);
CREATE TABLE IF NOT EXISTS console_upstream_events (
 seq bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, operation_id text NOT NULL,
 actor text NOT NULL, stage text NOT NULL, evidence jsonb NOT NULL DEFAULT '{}',
 recorded_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS console_upstream_operation_events ON console_upstream_events(operation_id, seq);
CREATE TABLE IF NOT EXISTS console_upstream_schedules (
 source_id text NOT NULL REFERENCES console_sources(id) ON DELETE RESTRICT,
 owner text NOT NULL, account_id text NOT NULL, group_id bigint NOT NULL,
 provider text NOT NULL, slot integer NOT NULL, binding text NOT NULL,
 interval_days integer NOT NULL CHECK (interval_days BETWEEN 1 AND 365),
 next_run timestamptz NOT NULL, enabled boolean NOT NULL, reason text NOT NULL DEFAULT '',
 PRIMARY KEY(source_id,account_id,group_id)
);
