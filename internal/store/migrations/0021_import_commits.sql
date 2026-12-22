CREATE TABLE import_commits (
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    import_id TEXT NOT NULL,
    fingerprint TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, import_id)
);
