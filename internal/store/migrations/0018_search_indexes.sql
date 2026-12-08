-- Substring search (ILIKE '%term%') and the domain/title filters cannot use a
-- btree or the full-text GIN index, so they scanned the whole collection. pg_trgm
-- makes those patterns indexable. The extension ships with PostgreSQL, but the
-- hosting user may lack SUPERUSER; the fallback keeps the migration applicable
-- (search stays correct, just unindexed) and is logged by the runner.
DO $$
BEGIN
    CREATE EXTENSION IF NOT EXISTS pg_trgm;
EXCEPTION WHEN insufficient_privilege OR feature_not_supported THEN
    RAISE NOTICE 'pg_trgm unavailable; substring search indexes were not created';
END
$$;

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_extension WHERE extname = 'pg_trgm') THEN
        EXECUTE 'CREATE INDEX IF NOT EXISTS raindrops_title_trgm_idx ON raindrops USING GIN (title gin_trgm_ops)';
        EXECUTE 'CREATE INDEX IF NOT EXISTS raindrops_excerpt_trgm_idx ON raindrops USING GIN (excerpt gin_trgm_ops)';
        EXECUTE 'CREATE INDEX IF NOT EXISTS raindrops_note_trgm_idx ON raindrops USING GIN (note gin_trgm_ops)';
        EXECUTE 'CREATE INDEX IF NOT EXISTS raindrops_link_trgm_idx ON raindrops USING GIN (link gin_trgm_ops)';
        EXECUTE 'CREATE INDEX IF NOT EXISTS raindrops_domain_trgm_idx ON raindrops USING GIN (domain gin_trgm_ops)';
    END IF;
END
$$;

-- Collections with the same scope are filtered by collection_id on every listing;
-- the partial indexes already cover the active rows, this one covers the rest.
CREATE INDEX IF NOT EXISTS raindrops_collection_trash_idx ON raindrops (owner_id, collection_id)
    WHERE collection_id = -99;
