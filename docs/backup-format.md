# Backup format

Boond backups are generated from **Settings → Backups** or `POST /v1/backup`.
The request returns a job id; poll `GET /v1/backups` until the backup is `ready`.
Tests and small scripts can pass `?wait=1` to build synchronously. A per-user rate
limit and a global generation slot prevent backup floods.
The generator reads bookmarks, Trash, related tags, highlights and collection
metadata from one database snapshot. Before marking the job ready it checks
the ZIP with the import reader and validates the import plan and bookmark count.
The archive must fit the smaller of 64 MiB and `BOOND_MAX_UPLOAD_BYTES`. The
expanded JSON manifest must fit 64 MiB. Imports accept up to 100,000 bookmarks
and 100,000 folders each. Failed jobs can be retried within the rate limit.

A backup ZIP contains three files.

| File | Purpose |
| --- | --- |
| `backup.html` | Nested Netscape bookmark file for Raindrop/browser interoperability |
| `backup.csv` | Flat CSV with folder paths for spreadsheet/import use |
| `backup.json` | Full-fidelity Boond manifest, used first when restoring a ZIP |

## `backup.json` — `boond.backup.v1`

The manifest is the source of truth. It contains:

- `user`: account profile and config (no password hash, TOTP secret, or recovery codes)
- `config`: the user config map
- `collections`: collection ID, `parentId`, title, description, slug, sort, color,
  cover, created/updated timestamps
- `raindrops`: all raindrop fields, including excerpt, note, tags, important, cover,
  media, file metadata, cache metadata, reminder, highlights, created/updated,
  canonical URL, duplicate key, and trash origin
- `tags`: sorted unique tags
- `counts`: collection, raindrop, tag, and highlight totals
- `schema`, `version`, `createdAt`, `checksumAlgorithm`, and `checksum`

The checksum is SHA-256 over the canonical JSON document with the `checksum` field set to an empty string.

## Per-user S3 destinations

Each account can optionally configure its own S3-compatible destination in
**Settings → Backups → Personal S3 backup**. The endpoint, bucket, prefix, access
key, optional SSE, and path-style flag are stored per user; the secret key is
encrypted with the server sealing key and is never returned by the API.

When a personal destination is enabled, new backups are uploaded there instead of
the operator-level `BOOND_S3_*` destination. Without one, the operator destination
is used when configured. The UI supports save, save-and-test, test, and remove;
ready backups also expose **Upload S3** and **Remove S3** actions. The server writes
`backups.destination` (`local`, `operator`, `user`) and `remote_error` so a failed
remote upload does not discard the local backup.

Each new remote copy records its endpoint, addressing style, bucket and exact
object key without storing another copy of the credentials. Changing settings
does not move previous backups. Restore the original destination settings before
downloading a remote-only ZIP or removing its remote copy. Changing credentials
alone is supported.

**Upgrade note.** Older records do not prove which bucket or prefix was used.
Migration 0019 flags these records for manual verification. Boond keeps the
local files and blocks automatic deletion and remote fallback for such records.
Use the original storage provider's console to recover these objects and verify
their contents before removing them. The associated database records remain
pending until an operator reconciles the legacy data.

User endpoints must use HTTPS unless `BOOND_USER_S3_ALLOW_PRIVATE=true`; the S3
client resolves and dials only public addresses unless that flag is enabled. This
prevents a user-configured endpoint from becoming an SSRF primitive.

## Media URL migration on startup

When the server starts it rewrites absolute `/media/...` URLs left behind by an
earlier deployment host (for example old collection covers, raindrop covers, user
avatars, and media arrays) to the current `BOOND_MEDIA_URL` origin. The rewrite is
idempotent and only touches URLs whose path contains `/media/`. This runs after
migrations and before the HTTP server starts serving.

## Automatic and S3 backups

`BOOND_AUTO_BACKUP=true` runs a per-user backup sweep using
`BOOND_BACKUP_INTERVAL` (default `24h`) and keeps the newest
`BOOND_BACKUP_RETENTION` ready backups per user. Failed jobs older than one
day are collected separately. Each successful generation retries pending
deletions. If removal fails, Boond keeps the tracking record and logs the error.

When `BOOND_S3_ENABLED=true`, every generated ZIP is uploaded to an
S3-compatible destination under the configured prefix:

```text
<BOOND_S3_PREFIX>/<userId>/<backupId>/backup.zip
```

The uploader supports AWS S3, MinIO, Cloudflare R2, Backblaze B2, Wasabi, and
other SigV4-compatible endpoints, including path-style buckets and SSE. A local
copy remains in `BOOND_STORAGE_PATH`; if it is missing, the ZIP download falls
back to S3.

## Restoring

The ZIP stores file metadata only. Back up the media volume separately and
verify that uploaded attachments are readable after disaster recovery.

Upload the whole backup ZIP to **Settings → Import**. The importer prefers
`backup.json` over the lossy HTML/CSV members and restores the collection tree,
descriptions, notes, flags, covers, tags, dates, and highlights. The HTML/CSV files
remain useful for interoperability with Raindrop and other bookmark managers.

## HTML compatibility fields

`backup.html` uses the nested `<DL>` tree and these attributes:

- `HREF`, `ADD_DATE`, `LAST_MODIFIED`, `TAGS`
- `DATA-COVER`
- `DATA-IMPORTANT`
- `DATA-NOTE`

The bookmark description is written as `<DD>`, matching Raindrop's export format.
The HTML importer restores `ADD_DATE` into each bookmark's created time, so sorting by creation date survives HTML as well as CSV/JSON round trips.


