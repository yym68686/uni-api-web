-- Base results and their follow-up plan commit together. A replacement
-- replica may send only tiers that the previous one never claimed.
ALTER TABLE console_sub_models ADD COLUMN IF NOT EXISTS pending_tiers TEXT[] NOT NULL DEFAULT '{}';
ALTER TABLE console_sub_models ADD COLUMN IF NOT EXISTS running_tiers TEXT[] NOT NULL DEFAULT '{}';
