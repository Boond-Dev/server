-- Commit deletion intent with the bookmark and quota changes.
CREATE TABLE purged_blobs (
    blob_key text PRIMARY KEY,
    retry_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX purged_blobs_retry_idx ON purged_blobs(retry_at);
