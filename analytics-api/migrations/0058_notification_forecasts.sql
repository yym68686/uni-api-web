-- Independent from the short-lived web job table. Older job cleaners can
-- continue to delete a plan after 24 hours without losing its evaluation.
CREATE TABLE console_notify_forecasts (
 owner text NOT NULL REFERENCES console_notify(owner) ON DELETE CASCADE,
 id text NOT NULL, revision bigint NOT NULL, started bigint NOT NULL,
 ends bigint NOT NULL, route text NOT NULL, shadow boolean NOT NULL,
 report boolean NOT NULL, snapshot jsonb NOT NULL,
 review jsonb, retry_at bigint NOT NULL DEFAULT 0,
 PRIMARY KEY(owner,id)
);
CREATE INDEX console_notify_forecasts_due ON console_notify_forecasts(owner,ends) WHERE review IS NULL;
CREATE INDEX console_notify_forecasts_history ON console_notify_forecasts(owner,started DESC) WHERE NOT shadow;
CREATE TABLE console_notify_points (
 owner text NOT NULL REFERENCES console_notify(owner) ON DELETE CASCADE,
 slot bigint NOT NULL, sampled bigint NOT NULL, route text NOT NULL,
 issue text NOT NULL, balances jsonb NOT NULL, PRIMARY KEY(owner,slot)
);
CREATE TABLE console_notify_scores (
 owner text NOT NULL REFERENCES console_notify(owner) ON DELETE CASCADE,
 wallet text NOT NULL, hours int NOT NULL, started bigint NOT NULL,
 route text NOT NULL, score jsonb NOT NULL,
 PRIMARY KEY(owner,hours,wallet,started)
);
CREATE INDEX console_notify_scores_expiry ON console_notify_scores(started);
CREATE INDEX console_notify_points_expiry ON console_notify_points(slot);
CREATE INDEX console_notify_forecasts_expiry ON console_notify_forecasts(ends);
