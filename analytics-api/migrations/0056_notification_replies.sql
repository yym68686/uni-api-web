-- A previous worker can dequeue and discard a private reply while alerts
-- are disabled. Keep private replies outside its polling scope during rollout.
CREATE TABLE console_notify_replies (
 id bigserial PRIMARY KEY,
 owner text NOT NULL REFERENCES console_notify(owner) ON DELETE CASCADE,
 revision bigint NOT NULL, message text NOT NULL, silent boolean NOT NULL,
 due timestamptz NOT NULL DEFAULT now(), created timestamptz NOT NULL DEFAULT now(),
 attempts integer NOT NULL DEFAULT 0, sending boolean NOT NULL DEFAULT false
);
CREATE INDEX console_notify_replies_due ON console_notify_replies(due,id);
