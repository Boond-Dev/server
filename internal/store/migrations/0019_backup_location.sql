ALTER TABLE backups ADD COLUMN remote_location TEXT NOT NULL DEFAULT '';
-- Existing copies have no reliable destination identity after a settings change.
UPDATE backups SET remote_error='Legacy S3 location unknown. Verify and remove the old object manually.'
WHERE destination IN ('user','operator') AND remote_error='';
ALTER TABLE backups ADD COLUMN delete_pending BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE backups ADD COLUMN remote_busy_until TIMESTAMPTZ;
