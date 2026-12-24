CREATE TABLE console_notify (
 owner text PRIMARY KEY REFERENCES console_users(username) ON DELETE CASCADE,
 revision bigint NOT NULL DEFAULT 0, rules jsonb,
 bot_id bigint UNIQUE, bot_name text NOT NULL DEFAULT '', secret text NOT NULL DEFAULT '',
 chat bigint NOT NULL DEFAULT 0, polling boolean NOT NULL DEFAULT false, cursor_id bigint NOT NULL DEFAULT 0,
 pending jsonb, pending_until timestamptz, last_sent bigint NOT NULL DEFAULT 0,
 delivery text NOT NULL DEFAULT '', poll_error text NOT NULL DEFAULT '', report_day text NOT NULL DEFAULT '',
 enabled_since bigint NOT NULL DEFAULT 0
);
CREATE TABLE console_notify_jobs (
 owner text NOT NULL, kind text NOT NULL, due timestamptz NOT NULL DEFAULT now(),
 lease text NOT NULL DEFAULT '', PRIMARY KEY(owner,kind)
);
CREATE TABLE console_notify_incidents (
 owner text NOT NULL, subject text NOT NULL, severity integer NOT NULL, summary text NOT NULL,
 opened bigint NOT NULL, last_sent bigint NOT NULL DEFAULT 0, last_bad bigint NOT NULL,
 PRIMARY KEY(owner,subject)
);
CREATE TABLE console_notify_outbox (
 id bigserial PRIMARY KEY, owner text NOT NULL, revision bigint NOT NULL, message text NOT NULL, silent boolean NOT NULL,
 due timestamptz NOT NULL DEFAULT now(), created timestamptz NOT NULL DEFAULT now(), attempts integer NOT NULL DEFAULT 0, sending boolean NOT NULL DEFAULT false
);
CREATE INDEX console_notify_outbox_due ON console_notify_outbox(due);
CREATE TABLE console_notify_usage (
 owner text NOT NULL, wallet text NOT NULL, bucket bigint NOT NULL, amount numeric NOT NULL,
 PRIMARY KEY(owner,wallet,bucket)
);
CREATE TABLE console_notify_checks (
 owner text NOT NULL, wallet text NOT NULL, failed integer NOT NULL DEFAULT 0,
 next_check bigint NOT NULL DEFAULT 0, reason text NOT NULL DEFAULT '', PRIMARY KEY(owner,wallet)
);
CREATE TABLE console_notify_plans (
 id text PRIMARY KEY, owner text NOT NULL, revision bigint NOT NULL, hours integer NOT NULL, send boolean NOT NULL,
 created timestamptz NOT NULL DEFAULT now(), result jsonb
);
CREATE INDEX console_notify_plans_pending ON console_notify_plans(owner,created) WHERE result IS NULL;
