-- Indexes for the periodic sweeps and the reminder scan. CleanupExpired deletes
-- by expires_at / revoked_at on every table it touches, and the reminder worker
-- scans raindrops by reminder_at, none of which had an index.
CREATE INDEX IF NOT EXISTS sessions_expires_idx ON sessions (expires_at);
CREATE INDEX IF NOT EXISTS sessions_revoked_idx ON sessions (revoked_at) WHERE revoked_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS jwt_replay_expires_idx ON jwt_replay (expires_at);
CREATE INDEX IF NOT EXISTS tfa_challenges_expires_idx ON tfa_challenges (expires_at);
CREATE INDEX IF NOT EXISTS email_tokens_expires_idx ON email_tokens (expires_at);
CREATE INDEX IF NOT EXISTS oauth_codes_expires_idx ON oauth_codes (expires_at);
CREATE INDEX IF NOT EXISTS oauth_tokens_revoked_idx ON oauth_tokens (revoked_at) WHERE revoked_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS audit_logs_created_idx ON audit_logs (created_at);

CREATE INDEX IF NOT EXISTS raindrops_reminder_idx ON raindrops (reminder_at)
    WHERE reminder_at IS NOT NULL AND deleted_at IS NULL AND collection_id <> -99;
