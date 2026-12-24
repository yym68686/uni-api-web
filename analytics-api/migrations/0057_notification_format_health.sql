-- Plain messages are retained for older workers and as a safe fallback.
ALTER TABLE console_notify_outbox ADD COLUMN markdown text NOT NULL DEFAULT '';
ALTER TABLE console_notify_replies ADD COLUMN markdown text NOT NULL DEFAULT '';
ALTER TABLE console_notify_incidents ADD COLUMN needs_rate boolean NOT NULL DEFAULT false;
CREATE TABLE console_notify_health (
 owner text PRIMARY KEY REFERENCES console_notify(owner) ON DELETE CASCADE,
 revision bigint NOT NULL, state integer NOT NULL,
 since bigint NOT NULL, sampled bigint NOT NULL
);
