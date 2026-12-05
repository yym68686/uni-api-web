-- Separate from the legacy account-group projection, including on old
-- replicas during a rolling release.
CREATE TABLE IF NOT EXISTS console_model_quality_history (
 id BIGSERIAL PRIMARY KEY, check_id TEXT NOT NULL UNIQUE,
 source_id TEXT NOT NULL REFERENCES console_sources(id) ON DELETE CASCADE,
 provider TEXT NOT NULL, model TEXT NOT NULL, rule TEXT NOT NULL,
 checked_at BIGINT NOT NULL, deadline TIMESTAMPTZ NOT NULL,
 verdict TEXT NOT NULL DEFAULT 'running', successful BOOLEAN NOT NULL DEFAULT false,
 result JSONB NOT NULL DEFAULT '{}'
);
CREATE INDEX IF NOT EXISTS console_model_quality_history_scope
 ON console_model_quality_history(model,rule,source_id,provider,id DESC);
