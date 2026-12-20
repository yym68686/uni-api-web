INSERT INTO console_management_view_epoch(relation_name) VALUES ('console_custom_channels');

CREATE TRIGGER console_custom_channels_view_insert AFTER INSERT ON console_custom_channels
REFERENCING NEW TABLE AS new_rows FOR EACH STATEMENT
EXECUTE FUNCTION console_management_view_epoch_write_v1('*');

CREATE TRIGGER console_custom_channels_view_update AFTER UPDATE ON console_custom_channels
REFERENCING OLD TABLE AS old_rows NEW TABLE AS new_rows FOR EACH STATEMENT
EXECUTE FUNCTION console_management_view_epoch_write_v1('id,owner,name,models,checks');

CREATE TRIGGER console_custom_channels_view_delete AFTER DELETE ON console_custom_channels
REFERENCING OLD TABLE AS old_rows FOR EACH STATEMENT
EXECUTE FUNCTION console_management_view_epoch_write_v1('*');

CREATE TRIGGER console_custom_channels_view_truncate AFTER TRUNCATE ON console_custom_channels
FOR EACH STATEMENT EXECUTE FUNCTION console_management_view_epoch_write_v1('*');
