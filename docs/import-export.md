# Import, export, and backups

This chapter expands SPEC §8.9–8.10. It defines parsers, formats, limits, and job
behaviour.

## 1. Import principles

- Preview with `PUT /v1/import/file`. This is read-only. The client keeps the
  original file in memory and sends it again with the preview ID and chosen
  mode to `PUT /v1/import/commit` when the user confirms.
- The server validates and saves the full tree in one transaction. In `new`
  mode it skips live duplicate URLs and restricts reuse to private owned
  collections with the same name and parent. In `all` mode it creates new
  private collections. The `from_scratch` mode replaces owned collections
  and moves existing live items to Trash only if the import succeeds.
- Keep a per-user receipt for completed imports so a lost response can be
  retried safely. The receipt contains no file or bookmark content.
- Older clients can still preview files and use the batch endpoints. Upgrade
  the server first, then refresh web and extension clients to use atomic import.

## 2. Supported formats

| Format | Detection | Folder support | Tags | Notes |
| --- | --- | --- | --- | --- |
| Netscape bookmarks HTML | `<!DOCTYPE NETSCAPE-Bookmark-file-1>` or `<DL><DT><H3` | yes, nested `<DL>` | `TAGS` attr | browser exports |
| Pocket HTML | `<title>Pocket Export</title>` or Pocket markup | yes | tags | |
| Instapaper HTML | Instapaper export markers | yes | tags | |
| Generic HTML | anchors with `href` | optional `<H3>` tree | attrs | fallback |
| CSV | header contains `url` | `folder` with `/` | `tags` quoted | Raindrop, Readwise, Instapaper, Notion, Diigo, Mymind |
| TXT | lines that parse as URLs | none (Unsorted) | none | one URL per line |
| JSON | array/object detection | varies | varies | Raindrop, Pinboard, Omnivore, Toby, Anybox |
| ENEX | `<en-export` | notebooks → folders | `<tag>` | Evernote web clips with source URL only |
| ZIP | `PK\x03\x04` | contained file | — | prefers the backup manifest, 64 MiB per expanded member |

Upload up to the smaller of 64 MiB and the configured upload limit. The server
accepts up to 100,000 bookmarks and 100,000 folders. Oversized uploads receive
413 `file_size_limit`. Unsupported files receive 422 `file_invalid`.

## 3. Response tree

```json
{
  "result": true,
  "items": [
    {
      "title": "Web",
      "folders": [
        {"title":"Default","folders":[],"bookmarks":[
          {"link":"https://aaa.com/a","title":"Name 1","lastUpdate":"2016-09-13T11:17:09.000Z","tags":["tag"],"excerpt":""}
        ]}
      ],
      "bookmarks": [
        {"link":"https://bbb.com/b","title":"Name 2","lastUpdate":"…","tags":["tag"],"excerpt":""}
      ]
    }
  ],
  "count": {"bookmarks":3,"folders":2,"tags":1,"duplicates":0,"highlights":0}
}
```

- `items` are root folders; bookmarks at the root are allowed.
- `title` may be empty; the client uses the folder name or "Untitled".
- `lastUpdate` optional; if absent, client uses now.
- `tags` are strings; dedupe case-insensitively but preserve first case.
- `excerpt` optional; `note` and `highlights` are not part of the documented import
  tree. Boond MAY include `note` and `highlights` for Raindrop backups; the client
  ignores unknown fields.
- `count` is advisory; the client also counts locally.

## 4. Netscape HTML

### 4.1 Parse

Use `golang.org/x/net/html` (not regex). A bookmark file is a sequence of `<DL>` lists:

```
<DL><p>
  <DT><H3 ADD_DATE="…" LAST_MODIFIED="…" PERSONAL_TOOLBAR_FOLDER="true">Folder</H3>
  <DL><p>
    <DT><A HREF="https://…" ADD_DATE="…" LAST_MODIFIED="…" TAGS="a,b" ICON="data:…">Title</A>
    <DD>Description
  </DL><p>
  <DT><A HREF="…">Root bookmark</A>
</DL><p>
```

Rules:

- `<H3>` starts a folder; the following `<DL>` contains its children. A folder may
  have bookmarks before/after nested folders.
- `<A HREF>` is a bookmark. `TAGS` is comma-separated; trim, drop empties, dedupe.
- `ADD_DATE`/`LAST_MODIFIED` are Unix seconds; convert to RFC3339. Ignore `ICON`.
- `<DD>` immediately following an `<A>` is the description/excerpt; strip HTML.
- Ignore `javascript:` and `place:` URLs; keep `http/https/ftp`? Boond accepts only
  http/https for raindrops; skip others (count as invalid).
- Decode HTML entities with the tokenizer; preserve Unicode.
- Depth limit 100; node limit 100k.
- Pocket/Instapaper exports use the same structure with different wrappers; detect by
  title/meta but parse the same way.

### 4.2 Export HTML

Generate a valid Netscape file:

```html
<!DOCTYPE NETSCAPE-Bookmark-file-1>
<META HTTP-EQUIV="Content-Type" CONTENT="text/html; charset=UTF-8">
<TITLE>Bookmarks</TITLE>
<H1>Bookmarks</H1>
<DL><p>
  <DT><H3 ADD_DATE="1735689600" LAST_MODIFIED="1735689600">Folder</H3>
  <DL><p>
    <DT><A HREF="https://example.com/" ADD_DATE="1735689600" LAST_MODIFIED="1735689600" TAGS="tag1,tag2" DATA-COVER="https://example.com/cover.jpg" DATA-IMPORTANT="false" DATA-NOTE="Private note">Title</A>
    <DD>Description or excerpt
  </DL><p>
</DL><p>
```

- Escape `&`, `<`, `>`, `"` in attributes, and text.
- `ADD_DATE`/`LAST_MODIFIED` = Unix seconds (UTC).
- `TAGS` comma-separated, no spaces around commas; quote the attribute.
- `<DD>` is the description/excerpt, matching Raindrop exports.
- `DATA-NOTE` carries the separate private note.
- `DATA-COVER` and `DATA-IMPORTANT` preserve cover and favorite state.
- Empty collections are emitted as empty nested `<DL>` nodes.
- For nested collections, emit nested `<DL>`.
- Sort per request `sort`; if manual `sort`, preserve collection order.
- Stream output; do not build the full string in memory.

## 5. CSV

### 5.1 Import

Header detection is case-insensitive and order-independent. Required `url`; optional
`folder`, `title`, `note`, `tags`, `created`, `excerpt`, `highlights`.

- `folder`: `/` separates nested folders (`a/b/c`). Empty → root/Unsorted.
- `tags`: if quoted, may contain commas; split on commas, trim, dedupe.
- `created`: Unix seconds/milliseconds or ISO 8601; parse both.
- `note`: may contain newlines; use RFC 4180 quoting.
- Ignore extra columns.
- Sky is the limit? Cap 100k rows.
- A row without a valid http(s) URL is skipped and counted as invalid; do not abort the
  whole file (the client shows counts).
- Duplicate URLs within the file: keep the first, count `duplicates`.

### 5.2 Export

Header:

```
id,title,note,excerpt,url,folder,tags,created,cover,highlights,important,last_update
```

- `folder`: full path with `/`, e.g. `Work/Research`.
- `tags`: comma-separated, quoted if needed.
- `created`, `last_update`: RFC3339 UTC.
- `excerpt`: bookmark description; written as `<DD>` in HTML.
- `note`: private note; written as `DATA-NOTE` in HTML.
- `cover`: cover image URL.
- `important`: boolean.
- `highlights`: JSON array or a ` | ` separated `text::note::color` list? Use a JSON
  string for fidelity; it will be quoted. Document it.
- `url`: original `link`.
- `id`: numeric raindrop ID.
- UTF-8 with BOM (`\xEF\xBB\xBF`) for Excel compatibility; still valid CSV.
- RFC 4180 quoting: double quotes doubled; fields containing comma, quote, CR/LF are
  quoted.
- Stream rows; flush periodically.

## 6. JSON

Accept:

- Raindrop backup: `{items:[...]}` or an array of raindrops with `link`, `title`,
  `excerpt`, `note`, `tags`, `collection`, `created`, `highlights`.
- Pinboard: array of `{href, description, extended, tags, time, shared, toread}`.
- Omnivore: array/object with `url`, `title`, `description`, `labels`, `createdAt`.
- Toby: `{lists:[{title, cards:[{url,title,description}]}]}`.
- Anybox/Mymind: arrays with `url`/`link`, `title`, `tags`, `folder`.
- Generic: an array of objects containing `url` or `link`; map best-effort.

Rules:

- Detect root shape; if unknown, return `parse_failed` with a hint.
- Preserve folder nesting when the format has lists/collections; otherwise root.
- Tags may be arrays or comma strings.
- Timestamps: ISO or Unix; convert.
- Cap 100k nodes; guard deeply nested JSON (`json.Decoder` with depth check).

## 7. ENEX

Evernote export is XML:

```xml
<en-export>
  <note>
    <title>…</title>
    <created>20240101T120000Z</created>
    <content><![CDATA[<en-note>…<a href="https://…">…</a></en-note>]]></content>
    <tag>tag1</tag>
  </note>
</en-export>
```

- Only import notes with a source URL (web clips). Extract the first http(s) href from
  the content; skip notes without one.
- Use `<title>` as title, `<tag>` as tags, `<created>` as created.
- Strip HTML to text for excerpt.
- Notebooks are not represented in ENEX; put all in root (or use the file name as a
  folder, optional).

## 8. TXT

- One URL per line; trim; ignore blank lines and lines starting with `#`.
- If a line is not a valid http(s) URL, skip and count invalid.
- No title/tags/folder.

## 9. ZIP

- Detect by magic; open with `archive/zip`.
- Reject entries with `..`, absolute paths, symlinks, or >100k entries.
- Enforce expanded size ≤2 GiB and compression ratio ≤100:1 per entry.
- If exactly one supported file inside, parse it. If multiple, parse the first
  supported file and report the others as ignored, or return 422 asking for one file.
- Never extract to disk; stream each entry into the parser with a `io.LimitReader`.
- The upload itself may be a ZIP; the 300 MB limit applies to the compressed bytes.

## 10. URL parsing

`GET /import/url/parse` is the metadata service used by create and drafts.

Pipeline:

1. Validate/normalize URL; reject non-http(s), credentials, private IPs.
2. Fetch with `SafeFetcher` (redirects ≤5, 5 MiB HTML, 20 s).
3. If content type is image/video/audio/PDF/EPUB, return a direct item:
   - title = filename or URL,
   - excerpt = "",
   - media = [{type, link:url}],
   - type = mapped,
   - meta = {possibleArticle:false, tags:[]}.
4. If HTML:
   - parse with `go-readability` (or `go-dom` + heuristics);
   - title: `og:title` → `<title>` → `<h1>` → URL;
   - excerpt: `og:description` → `meta[name=description]` → first paragraph;
   - media: `og:image`, `twitter:image`, `<img>` largest, YouTube thumbnail;
   - type: `og:type`/schema.org/YouTube/Vimeo/article heuristics;
   - canonical: `<link rel=canonical>` resolved against the URL;
   - site: `og:site_name` or hostname;
   - lang: `<html lang>` or detection from text (optional);
   - `possibleArticle`: readability success and text length > 500.
5. Sanitize and truncate title (1000), excerpt (10000), media (20).
6. Return `result:true` even on failure with the fallback item and an `error`.

SSRF, timeouts, and size limits are in [`auth-security.md`](auth-security.md#ssrf-and-outbound-fetch-policy).

## 11. URL existence

`GET /import/url/exists?url=` and `POST /import/url/exists {urls}`:

- Normalize each URL with the duplicate key.
- Query `raindrops` for the current user, active, matching keys.
- Return `ids` (unique, ascending) and `duplicates`:
  `[{"link": <original link of existing item>, "_id": id}]`.
- `duplicates` uses the **existing item's** `link`, because the client compares
  `dup.link == item.link` exactly (`app:src/data/sagas/import.js#L149-L154`). If the
  URLs differ by normalization (e.g. `http` vs `https`), the client may not filter it;
  return the input URL as `link` as well? Best: include both the stored link and a
  `normalized` field, and set `link` to the stored link (matching the docs). The client
  also accepts `ids` and can filter by ID; do not rely solely on string equality.
- Max 1000 URLs; dedupe input; return quickly (indexed query).

## 12. Backup generation

### 12.1 Trigger

- `GET /backup`: generate a backup; return the legacy plain-text message or JSON.
- Automatic scheduler (opt-in with `BOOND_AUTO_BACKUP=true`): run at
  `BOOND_BACKUP_INTERVAL`, retain `BOOND_BACKUP_RETENTION` per user.
- Manual requests: 1 per 10 minutes; if a recent ready backup exists, return the same
  message and do not generate another.

### 12.2 Snapshot

- Use a `REPEATABLE READ` transaction (or a consistent snapshot) to read collections,
  raindrops, highlights, tags, groups, and config.
- Exclude uploaded file bytes; include `files` metadata so the user knows what exists.
- Include trashed items? Product docs say "everything"; backups should include Trash
  so a restore can recover accidental deletion. Mark `collection` as `-99`; the import
  can put them in Trash or skip. Document.
- Include public/sharing metadata? No collaborator emails/tokens; include collection
  `public` and `parent` to reconstruct structure. Do not include shares (privacy).
- Include highlights and notes.
- Format: `backup.html` (nested Netscape folders), `backup.csv`, and `backup.zip`
  containing HTML + CSV + `backup.json` (`boond.backup.v1`).
- `backup.json` includes account/config, collection IDs/parents, all raindrop fields,
  tags, highlights, cover/media/file metadata, timestamps, schema version, and a
  SHA-256 checksum. Importing the ZIP prefers it over HTML/CSV.
- S3-compatible uploads are keyed by `<prefix>/<userId>/<backupId>/backup.zip`.
- Uploaded file bytes are excluded; file metadata is included.

### 12.3 Status and retention

`backups.status`: `queued` → `ready` | `failed`. On success, SMTP sends the user a
link to the backups page when configured. Automatic sweeps retain the newest
`BOOND_BACKUP_RETENTION` rows and delete older local/S3 artifacts. Failed automatic
backups are retried on the next sweep.

### 12.4 Download

`GET /backup/{id}.{format}`:

- Owner only; 404 otherwise.
- `format` ∈ `html`, `csv`, `zip`; ZIP falls back to S3 when the local copy is absent.
- Stream from object storage; `Content-Disposition: attachment`.
- Set `Cache-Control: private, no-store`.
- Do not expose a permanent public URL.

## 13. Export semantics

- Collection scope: `0` all active (not Trash); `-1` Unsorted; positive collection
  (with `nested=true` if requested); `-99` Trash allowed for export? The UI does not
  offer it; allow with owner permission.
- Search/sort apply before export; `ids` restricts to selected.
- `zip` for `0` with no filters includes all uploaded files referenced by active items;
  for a collection, only its files. Include a `manifest.json` with raindrop IDs and
  filenames. Do not include archives or backups.
- Filenames: `raindrops-<collection>-<YYYYMMDD>.<ext>`, sanitize collection title if
  used. Use ASCII fallback and `filename*` for Unicode.
- Stream with a bounded buffer; cancel on client disconnect; log partial exports.

## 14. Limits and errors

| Condition | Response |
| --- | --- |
| Upload >300 MB | 413 `file_size_limit` |
| ZIP expanded >2 GiB / >100k entries | 422 `file_invalid` |
| Parse timeout | 422 `parse_timeout` (or 504) |
| Unsupported format | 422 `file_invalid` |
| No bookmarks found | 200 `{result:true,items:[],count:{...0}}` |
| Duplicate-only file | 200 with empty items and duplicate count |
| Export >2 GiB | 413 `export_too_large` |
| Backup not ready | 404/409 `backup_not_ready` |
| Backup expired | 404 |

## 15. Test fixtures

Maintain `testdata/import/` with:

- Chrome, Firefox, Safari, Edge Netscape exports (nested, tags, descriptions).
- Pocket and Instapaper exports.
- Raindrop HTML/CSV backup.
- Readwise/Notion/Diigo/Mymind CSV.
- Pinboard/Omnivore/Toby/Anybox JSON.
- Evernote ENEX with web clips and notes without URLs.
- TXT with duplicates/invalid lines.
- ZIP with one HTML, ZIP bomb, path traversal, oversized.
- Unicode/emoji/quotes/newlines.
- 10k-row CSV for performance.

Golden tests compare the parsed tree and counts. Fuzz the HTML/CSV/JSON/ENEX parsers
for panics and excessive memory.
