ALTER TABLE console_site_detection_limits
    ADD COLUMN IF NOT EXISTS model_tuning JSONB NOT NULL DEFAULT '{}'::jsonb;
