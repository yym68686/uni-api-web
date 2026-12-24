-- Discovery never grants availability or modifies a serving route.
CREATE TABLE console_site_model_catalogs (
 account_id text NOT NULL, group_id bigint NOT NULL,
 models text[] NOT NULL DEFAULT '{}', added text[] NOT NULL DEFAULT '{}',
 source text NOT NULL DEFAULT '', refreshed_at timestamptz,
 attempted_at timestamptz NOT NULL, failed boolean NOT NULL,
 PRIMARY KEY(account_id,group_id),
 FOREIGN KEY(account_id,group_id) REFERENCES console_sub_targets(account_id,group_id) ON DELETE CASCADE
);
CREATE TABLE console_site_model_preferences (
 owner text NOT NULL, model text NOT NULL, protocol text NOT NULL,
 PRIMARY KEY(owner,model)
);
