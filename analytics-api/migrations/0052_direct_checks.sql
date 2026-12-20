-- A direct probe has no gateway FK. Keep the queue tied to its owner through
-- the saved channel. A new probe identity fences work after credential edits.
ALTER TABLE console_custom_channels
  ADD COLUMN revision text NOT NULL DEFAULT gen_random_uuid()::text,
  ADD COLUMN probe_identity text NOT NULL DEFAULT gen_random_uuid()::text;
DROP TRIGGER console_custom_channels_view_update ON console_custom_channels;
CREATE TRIGGER console_custom_channels_view_update AFTER UPDATE ON console_custom_channels
REFERENCING OLD TABLE AS old_rows NEW TABLE AS new_rows FOR EACH STATEMENT
EXECUTE FUNCTION console_management_view_epoch_write_v1('id,owner,name,models,checks,revision,probe_identity');

CREATE TABLE console_direct_checks (
  channel_id text NOT NULL REFERENCES console_custom_channels(id) ON DELETE CASCADE,
  identity text NOT NULL,
  model text NOT NULL,
  kind text NOT NULL,
  state text NOT NULL DEFAULT 'queued',
  total bigint NOT NULL DEFAULT 0,
  successful bigint NOT NULL DEFAULT 0,
  passed bigint NOT NULL DEFAULT 0,
  full_check boolean NOT NULL,
  run_id text,
  deadline timestamptz,
  message text NOT NULL DEFAULT '',
  result jsonb,
  updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY(channel_id,identity,kind,model)
);
CREATE INDEX console_direct_pending ON console_direct_checks(updated_at) WHERE state='queued';
INSERT INTO console_management_view_epoch(relation_name) VALUES ('console_direct_checks');
CREATE TRIGGER direct_insert AFTER INSERT ON console_direct_checks REFERENCING NEW TABLE AS new_rows
FOR EACH STATEMENT EXECUTE FUNCTION console_management_view_epoch_write_v1('*');
CREATE TRIGGER direct_update AFTER UPDATE ON console_direct_checks REFERENCING OLD TABLE AS old_rows NEW TABLE AS new_rows
FOR EACH STATEMENT EXECUTE FUNCTION console_management_view_epoch_write_v1('*');
CREATE TRIGGER direct_delete AFTER DELETE ON console_direct_checks REFERENCING OLD TABLE AS old_rows
FOR EACH STATEMENT EXECUTE FUNCTION console_management_view_epoch_write_v1('*');
CREATE TRIGGER direct_truncate AFTER TRUNCATE ON console_direct_checks
FOR EACH STATEMENT EXECUTE FUNCTION console_management_view_epoch_write_v1('*');

ALTER TABLE console_model_fingerprints ADD COLUMN custom_channel_id text REFERENCES console_custom_channels(id) ON DELETE CASCADE;
