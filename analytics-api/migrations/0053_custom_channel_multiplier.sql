-- Console-only reference price. Do not include it in gateway definitions or probe identity.
ALTER TABLE console_custom_channels
  ADD COLUMN multiplier double precision NOT NULL DEFAULT 1
  CHECK (multiplier >= 0 AND multiplier < 'Infinity'::double precision);

DROP TRIGGER console_custom_channels_view_update ON console_custom_channels;
CREATE TRIGGER console_custom_channels_view_update AFTER UPDATE ON console_custom_channels
REFERENCING OLD TABLE AS old_rows NEW TABLE AS new_rows FOR EACH STATEMENT
EXECUTE FUNCTION console_management_view_epoch_write_v1('id,owner,name,models,checks,revision,probe_identity,multiplier');
