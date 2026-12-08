Boond audit: bugs, security, improvements & QoL
Scope: ~18.8k lines of first-party Go (89 files) plus the web/extension override layer and the ops files. go build, go vet and go test ./... all pass today; integration tests couldn't run locally (they need embedded Postgres binaries, no cache/network here), so this is static + reasoning audit, with every high-severity item below personally re-read in the source.

Shape of the result: ~85 raw findings from the per-area audits, deduped to ~70. 2 critical, 12 high, ~25 medium, the rest low/polish. The auth primitives are solid; the problems are mostly in composition (who is allowed to do what) and in the client patch layer, where two guaranteed ReferenceErrors and a service-worker origin bug were verified against shipped bundles.

1. Critical
1. A scoped OAuth bearer token can be laundered into a full session. tfa.go:325 uses requireUser for GET /v1/auth/jwt, so a bearer token is accepted. server.go:659 (scopeAllows) has no rule for /auth/jwt, so any non-empty scope passes, and a read token is allowed because it's a GET. The endpoint mints a login JWT, and POST /v1/auth/jwt (unauthenticated) exchanges it for a boond_session cookie. A read-only integration token becomes full account access, including admin. Fix: require requireSessionUser in jwtHandoff; never mint login JWTs for bearer requests.

2. OAuth /authorize lets a bearer caller grant itself * scope. oauth.go:239 accepts bearer auth, and the POST path (:273-292) skips consent and takes scope straight from the request. A token with only user scope can create its own OAuth client (/oauth/clients is in the user scope bucket), POST decision=allow&scope=*, and exchange the code for an unrestricted token. Fix: require a cookie session for authorize, or intersect requested scopes with the authenticating token's scopes and force a consent step.

2. High
3. Read-only collaborators can delete bookmarks. store/raindrops.go:206 (BatchDeleteRaindrops) only calls GetRaindrop (read access ≥ viewer) before trashing/hard-deleting; dangerAll=true trashes the whole shared tree. The single-item path checks canWriteRaindrop, so this is an inconsistency, not design. Fix: write-check every item before mutating.

4. Merging a collection into its own descendant destroys the destination and orphans bookmarks. store/merge.go:26 only skips source == to. With A → B and {"to":B,"ids":[A]}, B is inside A's subtree: bookmarks are moved into B, then B is deleted (also via ON DELETE CASCADE), raindrops.collection_id has no FK, and the API still returns success. Fix: reject when to is a descendant of any source (isDescendant).

5. Cross-tenant media deletion via a user-settable cover URL. httpapi/uploads.go:363 (deleteMedia) accepts any key under MediaURL, and a cover can be set to any https URL (raindrops.go:94, collections accept it unchecked). Set your cover to a victim's public cover/avatar/file URL, upload a new cover, and the victim's blob is opened, charged against your quota and deleted. Fix: require the key to be under the caller's own covers/<id>/, avatars/<id>/ prefix.

6. Crafted backup JSON crashes the whole server (unrecoverable stack overflow). import.go:437 aliases nodes by _id; duplicate ids with a self-parent make nodes[1] its own child, and collectImportCounts recurses forever. Go stack exhaustion is a fatal runtime error, not a recoverable panic, so any authenticated user can kill the process with one /v1/import/file request. Fix: reject duplicate ids/cycles and cap depth before traversal.

7. IPv6 bookmarks cause a nil-pointer panic. platform/url.go:50 rebuilds u.Host without brackets; url.Parse("https://::1/") then returns (nil, err) (verified empirically), and archive.go:44 / :112 discard the error and call u.Hostname(). In the archive worker goroutine (no recoverer) that would kill the process; via HTTP it's a 500. ValidatePublicURL at :217 already guards u == nil, which shows the gap is accidental. Fix: preserve brackets and check the parse error everywhere.

8. Re-importing your own export silently imports nothing. import.go:164 prefers manifest.json inside a ZIP, but the server's own export writes manifest.json = {"count":N} (exports.go:107). It parses to an empty tree and never falls back to bookmarks.html. Fix: only accept manifest.json with the boond.backup.v1 schema, else try the next member.

9. MV3 background falls back to Raindrop's API. extension/.../data/constants/app.js:5 reads the configured server from localStorage, which doesn't exist in a service worker, so API_ENDPOINT_URL becomes 
https://api.raindrop.io/v1/
. Confirmed in the shipped bundle, and the Firefox manifest still grants *://api.raindrop.io/* (manifest.json) - so the background can query the user's Raindrop account. Fix: resolve the origin asynchronously from browser.storage.local in the background and drop the host permission.

10. TOTP codes are replayable ~3 times. tfa.go:299 validates with the library's ±1 skew but records time.Now()/30 as the accepted step (security.go:48). One observed code is accepted at steps X, X+1 and X+2. Fix: identify the matched counter and accept only matched > last_step.

11. Extension crashes: environment is not defined. links.js:33 uses environment but only imports APP_BASE_URL; the web copy imports it. No webpack define supplies it. This module is imported by the account layout, profile menu, TFA page and invite dialog.

12. Extension crashes: hooks not imported. clipper/header.js:18 calls useDispatch() and useCallback() with neither imported from react/react-redux.

13. Backups never include Trash. backups.go:118 exports with collection 0, which covers real collections and Unsorted but never -99 (store/raindrops.go:52). Accidentally deleted bookmarks can't be recovered from a backup even though backup_manifest.go preserves trashedFrom. Fix: export Trash separately and merge.

Also high-impact and verified: hard-deleting trashed items leaks blobs and quota - the single-delete handler cleans up (raindrops.go:262) but batch delete doesn't (raindrops.go:317), and cached archive HTML (cache/<user>/<id>.html, up to 70 MiB each) is never deleted at all.

3. Medium
Authorization / tenancy

Highlights are scoped by raindrop, not user: any collaborator can read private highlight notes and update/delete another user's highlights by id (store/raindrops.go:287, :381) - ListHighlights does filter by user, so intent is unclear; the overwrite is clearly wrong.
Tag listing leaks across tenants: tagScopeIDs appends the global -1 sentinel, so r.collection_id = ANY($2) matches everyone's Unsorted items (store/tags.go:49, query at :25).
GET /v1/tag?tag=x deletes a tag (server.go:170, tags.go:125): mutating GET, CSRF-exempt, allowed for read scope.
Extension origins are trusted unconditionally for credentialed CORS (server.go:709) while docs imply an allowlist - needs a browser check on whether cookies attach, but the origin reflection + Allow-Credentials is broad.
2FA setup/enable/disable needs only a session (tfa.go:129, :249): a stolen session can enroll its own authenticator and lock the owner out. Password re-auth is expected per the docs.
Email change revokes no sessions and doesn't notify the old address (user.go:49).
Crashes / DoS

sanitizeFilename slices with a negative bound when the extension is longer than 120 chars (uploads.go:471) → 500 on upload.
page*perpage overflows for huge page, then out[start:end] panics (raindrops.go:465); the same unchecked product creates negative SQL OFFSET in store listings.
Login rate-limit key is built from an unbounded email string (auth.go:60); megabytes per key are retained for 15 min. Same in forgot-password. Hash the key and cap email length first.
InTx has no deferred rollback (store.go:129): a panic inside the callback leaks a pooled connection.
Security hardening

STARTTLS is opportunistic: if the server doesn't advertise it, mail continues in plaintext despite BOOND_SMTP_STARTTLS=true (mailer.go:72); no post-dial deadline either, so a stalled server leaks the goroutine.
S3 SSRF denylist is weaker than archive's: 64:ff9b::/96 (NAT64) and 2002::/16 are rejected in archive.go:196 but not s3.go:86.
SigV4 canonical URI uses EscapedPath (s3.go:227), which leaves sub-delims like $&()=: unescaped; a prefix containing them yields SignatureDoesNotMatch on every backup.
The JWT/sealing secret lives under BOOND_STORAGE_PATH (config.go:395), which is admin-editable (config.go:328). ValidateOverrides runs a full Load() just to validate, so saving a new storage path creates a new secret as a side effect - then all sessions die and TOTP/S3/SMTP secrets become undecryptable (main.go:73 silently drops them).
Secret file is written non-atomically and any ≥32-byte content is accepted on read (config.go:397).
parseIssues is a package global mutated by concurrent Load() calls from admin saves - a validation race (config.go:86).
Functional bugs

Moving a raindrop to Trash via collectionId:-99 is impossible: resolveWriteOwner rejects it first (update.go:23), making the -99 handling at :95 dead code.
Collection merge opens a transaction then calls GetCollection, which takes a second pool connection (merge.go:22) - at MaxConns concurrent merges this deadlocks.
doneURIAllowed rejects every non-http(s) scheme (tfa.go:388), so the documented desktop handoff (rnio://…) can never work.
OAuth code/refresh tokens are consumed before client/redirect/PKCE checks (oauth.go:373, :401), so a stolen code can be burned by any client.
Huge uploads/backup downloads still time out: extendReadDeadline/extendWriteDeadline silently no-op because statusWriter lacks Unwrap (server.go:382, :412). The server's 60 s read / 120 s write timeouts win.
rateLimit runs before authenticate (server.go:114), so the per-user limiter branch is dead - everyone behind one NAT shares a bucket.
Web "log out of all devices" uses GET (web user.js:209) but the server only revokes all on POST (auth.go:230); the extension copy was already fixed.
Extension welcome page still links to api.raindrop.io/v1/auth/google|apple and app.raindrop.io/account/signup (welcome/index.html:290).
Web client still uses Raindrop's rdl.ink favicon/render, preview.systems and beta-ai.raindrop.io (web constants app.js:13).
JoinCollection inserts the share before checking the collection id (sharing.go:186); batch collection delete swallows every error and always reports success (collections.go:222).
Email confirmation doesn't check the token's email against the account's current email; password reset doesn't invalidate older reset tokens; forgot-password's per-email limit lets an attacker lock the victim out.
OAuthTestToken ignores its rotate argument, so even a GET rotates (and GET is CSRF-exempt).
Tag length is checked in bytes somewhere (store/raindrops.go:333) and runes elsewhere: a valid 40-rune CJK tag is silently dropped.
EmptyTrash/CleanCollections never bump last_action, so clients don't refresh.
Links() returns early when a user has no collections, hiding their Unsorted bookmarks (store/links.go:17).
S3 DownloadBackup silently truncates objects over 1 GiB (s3.go:130).
blob.Local.Exists leaks a file descriptor per call (local.go:117).
4. Low / polish
Archive sanitizer doesn't check/remove srcset, background or ping (archive.go:250); relative URLs resolve against the pre-redirect URL (:172); publicHost DNS isn't context-bound (:179).
web/nginx.conf caches sw.js (and the webmanifest) for a year as immutable (nginx.conf:16) - a future real service worker would never update; the asset rule also emits duplicate Cache-Control.
Web index.html still advertises Raindrop's iOS/Android apps and @raindrop_io, and its CSP leaves connect-src/frame-src at * (web/build/index.html); nginx sends no CSP or X-Frame-Options.
The docker entrypoint interpolates env values unescaped into config.js (40-boond-config.sh).
web/overrides/.../languages/index.json omits da/fi although the files exist.
Background loops (reminder/purge/cleanup) are started with context.Background() and never cancelled before st.Close() (main.go:132); a panic in them is unrecovered.
Reminder sweep can double-deliver across replicas and loses reminders on partial error (reminders.go:55).
boond --help and typos try to load config and connect to Postgres before failing; case "version" at main.go:107 is dead.
boond admin reset-tfa ignores the revocation error (main.go:289).
domain.AsError(nil) produces an Internal error rather than nil (errors.go:78).
Stale docs: README has a literal \n\n at README.md:131; .env.example omits BOOND_BOOTSTRAP_*, BOOND_DB_MAX_CONNS, BOOND_JWT_DONE_URIS; docker-compose.yml:18 still says the Dockerfile "is not committed yet".
OpenAPI is hand-maintained and drifts: 38 documented paths vs a much larger router; /v1/import is documented as JSON POST which doesn't exist (openapi.json:1716).
Config limits ExportMaxBytes, ArchiveMaxBytes, LinkCacheMaxSize and SMTPPort are never validated (config.go:140) - 0 disables the blob cap.
web and extension override trees duplicate the build config byte-for-byte, and drift has already caused real regressions (icon picker data-URL covers, unconditional crossOrigin, GET logout).
5. Improvements & QoL (beyond bugs)
Product features worth adding

Reminder delivery - reminders are swept and logged but never pushed/emailed (main.go:394); the push_devices table exists and is unused.
Broken-link scanning - the broken column and filter exist, but nothing populates them.
Dropbox/Google Drive/OneDrive backup destinations (only S3 today), and social sign-in (stubs return 501).
Archive cache janitor - cached archives are unbounded and unaccounted; a periodic sweep of cache/* without a raindrop row would also reclaim leaks.
Admin UI for TFA reset / session revocation - currently CLI-only (boond admin reset-tfa).
Import fidelity - restoring backup.json drops media/file/reminder/type/order and never verifies its checksum; a round-trip test on the backup format would catch this class.
Performance

N+1 per raindrop: tags and highlights are two extra queries per row (store/raindrops.go:117) - batch with ANY($1).
Free-text search is leading-wildcard ILIKE over four columns (store/search.go:145); the GIN search_vector index is used only for ranking.
TouchSession writes on every authenticated request (server.go:471) - throttle to once a minute.
Stats calls RefreshStats, i.e. a GET performs a write (store/users.go:432).
Missing indexes for reminder sweeps and token-expiry cleanup (maintenance.go:12).
Exports/backups build everything in memory before checking ExportMaxBytes (exports.go:53).
DX / CI

The web-image workflow runs no tests or lint; add eslint (no-undef alone would have caught both extension ReferenceErrors) and a build check for the override trees.
Add an integration-test Postgres cache (or TestMain sharing one instance) so make test-integration works offline.
Add a router-vs-OpenAPI consistency test.
Generate the web and extension override trees from one source to stop drift.
What's solid: Argon2id with bounded hash parsing and concurrency slots, hashed session/bearer/refresh tokens, HS256 pinned verification with audience/issuer/expiry, AES-GCM sealed TOTP secrets via HKDF, parameterized SQL throughout (no injection found), archive SSRF defense combining pre-check and dial-time IP control (DNS rebinding covered), sandboxed CSP on served archive HTML, zip-bomb caps in import, admin authorization requiring both cookie session and is_admin, and a genuinely useful 90-test suite with embedded-Postgres integration coverage.

6. Suggested fix order
Auth escalation pair (findings 1-2) - highest impact, small diffs.
Authorization/data-loss cluster: batch-delete write check, merge descendant guard, deleteMedia prefix check, hard-delete blob cleanup.
Import: cycle guard (process-killing DoS) and manifest preference (silent data loss).
TOTP matched-step fix.
IPv6 normalization + nil checks, sanitizeFilename, page overflow.
Client crashes: two missing imports, then the MV3 storage-origin fix and the remaining Raindrop URLs.
Ops/config: STARTTLS strictness, secret location, SigV4 encoding, .env.example/README/OpenAPI drift.