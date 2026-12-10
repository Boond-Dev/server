# Boond test and conformance plan

**Status:** draft for implementation review. Normative for test authoring; contains no
production code.

**Implemented coverage (2026-11-30):** unit tests cover lossless HTML/manifest/zip
round-trips, S3 SigV4 uploads, mail formatting, and admin login/route guards.
Embedded-Postgres integration tests cover import/export backups, duplicate detection
and filters, admin login/APIs, extension origins, and the existing auth/CRUD/sharing
flow. Load/security/restore-drill suites remain future work. `[assumption]` marks a dependency not stated in the spec — an assumption is
a bug in this plan until the owning chapter confirms it.
## 1. Assumptions
| # | Assumption | If wrong |
| --- | --- | --- |
| A1 | Go 1.23+, `testing` + `go-cmp` + `testify/require` | helper layer only |
| A2 | Layout follows `implementation-plan.md`: `cmd/boond`, `internal/{httpapi,domain,store,jobs,media,search,policy,testutil,...}` | import paths move, intent does not |
| A3 | testcontainers-go + `postgres:16-alpine`; MinIO for S3 profile, temp dir otherwise | S3 presign untested |
| A4 | API runs in-process via `httptest.NewServer` around the real handler | routing/CORS/middleware unproven |
| A5 | Injectable clock; fixtures pin now to `2026-01-15T00:00:00.000Z` | timestamp goldens flake |
| A6 | Fixtures insert explicit IDs with `OVERRIDING SYSTEM VALUE` + `setval` | goldens must mask IDs |
| A7 | `SafeFetcher` accepts injected resolver/dialer | SSRF and rebinding tests cannot be deterministic |
| A8 | MailHog captures SMTP; Google/Apple/FCM faked at the HTTP transport | provider flows untestable offline |
| A9 | `BOOND_RATE_*` configurable so suites use small windows | tests wait 60 s or skip |
| A10 | CI runner: Linux amd64, 4 vCPU, 8 GiB, local NVMe; perf targets apply only there | numbers not portable |
| A11 | Public descendants inherit by default (SPEC §9, `sharing-public.md` §5.1); `BOOND_PUBLIC_DESCENDANTS=explicit` is the opt-in strict mode | both modes must be tested; default fixture uses inherit |
| A12 | `GET /backup` is `text/plain` unless `Accept: application/json` | golden coverage wrong |
| A13 | Server exposes `/media/*` even when `BOOND_MEDIA_URL` is a CDN | media tests need a proxy |
| A14 | Conformance uses patched builds per `client-compatibility.md` §12 | suite skipped; gate must block |
## 2. Test pyramid and suites

Seven layers. A defect belongs in the lowest layer that can express it; higher layers assert
only wire bytes, browser behaviour, or timing.

| Layer | Location | Proves | Tooling | Size | Budget | Cadence |
| --- | --- | --- | --- | --- | --- | --- |
| L1 unit | beside source | URL normalization, search AST, parsers, serializers, policy math | `go test` | ~70% of tests, 1200+ | < 90 s | every PR |
| L2 store | `internal/store/*_test.go` | SQL, transactions, constraints, access CTE, outbox, reorder | testcontainers | 150 tests | < 6 min | every PR |
| L3 contract | `internal/httpapi/contract/` | status, headers, envelope, types, errors, pagination, auth matrix, aliases | `httptest` + JSON Schema | ~450 cases | < 4 min | every PR |
| L4 e2e | `test/e2e` | multi-step journeys on a booted server | Go HTTP client | 40 journeys | < 8 min | PR subset, full on merge |
| L5 conformance | `test/conformance` | real web/extension/desktop/Android builds | Playwright, `_electron`, Appium | 14 journeys | < 25 min | nightly, release |
| L6 load | `test/load` | latency, throughput, memory at 10k and 100k | k6, vegeta | 12 scenarios | < 45 min | nightly, release |
| L7 security | `test/security` | SSRF, XSS, SQLi, traversal, IDOR, fixation, redirects, leakage | Go + corpora | 200+ cases | < 5 min subset | PR subset, full nightly |

The contract layer is deliberately the largest: the product promises a wire contract and
goldens cost less than browser journeys. Commands: unit
`go test -race -shuffle=on ./internal/...`; store `go test -race ./internal/store/...`;
contract `go test ./internal/httpapi/... -run TestContract`; e2e `go test ./test/e2e/...`;
security `go test ./test/security/...`; conformance `npx playwright test test/conformance`
plus `./scripts/conformance-android.sh`; load `k6 run test/load/<scenario>.js`. CI uses
`-count=1`, prints the shuffle seed, and never `-short`.
## 3. Layout, naming, helpers

```
internal/<pkg>/<subject>_test.go        unit tests (same package)
internal/store/                         TestMain owns one container; DB per test from template
internal/httpapi/contract/                  one file per route family + harness
  testdata/{golden,schema}/             normalized bodies, envelope/entity JSON Schemas
test/{e2e,conformance,load,security}/   journeys, clients, scripts, corpora
testdata/{fixtures,import,fuzz,security}/
internal/testutil/                      clock, seed, login, request, golden helpers
```

| Kind | Pattern | Example |
| --- | --- | --- |
| test | `Test<Subject><Behaviour>` | `TestTrashRestoreKeepsOriginalCollection` |
| subtest | `actor/condition` | `t.Run("viewer/cannot-write", …)` |
| golden | `<METHOD>_<path-slug>__<case>.json` | `GET_raindrops-collection__page-past-end.json` |
| fixture | `<format>-<variant>.<ext>` | `netscape-nested-tags.html` |
| fuzz | `Fuzz<Parser>` | `FuzzSearchQueryParser` |

Rules: no `TestMain` outside store and e2e; no shared mutable package state; no `time.Sleep`
outside the job-poll helper; helpers call `t.Helper()`; assertions name field, want, and got.
Helpers set up and normalise, never assert business rules, never change shape per caller.

| Helper | Contract |
| --- | --- |
| `NewServer(t, opts…)` | router + DB + storage; `t.Cleanup` shuts down |
| `Seed(t, db, profile)` | applies fixtures and asserts expected row counts |
| `Login(t, srv, user)` | cookie jar + bearer token for a fixture user |
| `DoJSON/DoRaw/DoForm/DoMultipart` | status, headers, decoded body, raw bytes |
| `AssertEnvelope`, `AssertFieldTypes`, `AssertGolden` | shape, JSON Schema, masked byte compare |
| `FreezeClock`, `WaitForJob` | deterministic time and job synchronisation |
| `CaptureMail`, `FakeOrigin` | mail assertions; recording local outbound origin |
| `RequireDocker` | skips locally, never fails CI |

Golden masking is explicit per field: media URLs reduce to path, `lastAction`/`version`
become `"<token>"`, ids `"<24hex>"`, timestamps `"<ts>"`; request-id and rate-limit headers
compare by predicate. `-update` rewrites goldens; a golden-only diff is a contract change
needing the `contract-change` label.
## 4. Test data and fixtures
### 4.1 Deterministic identities
| Entity | IDs | Purpose |
| --- | --- | --- |
| users | 100 admin, 101 alice owner, 102 bob viewer, 103 carol member, 104 dave outsider, 105 erin unverified, 106 frank owner 2 | authz matrix, public gate, cross-owner isolation |
| collections | `1,000,001` Development, `…002` Go, `…003` Testing (depth 3), `…004` Public Design, `…005` private child of `004`, `…006` Shared Viewer, `…007` Shared Child, `…008` Shared Member, `…009` Empty, `…010` Unicode 日本語 🚀, `…011–015` depth chain | tree, sharing, public, clean |
| raindrops | `1,000,000,001–060` | state matrix §4.3 |
| tags / highlights / files | 1–40 / `0000…0001–0030` / UUIDv5(name) | counts, export, media |
| backups / clients / invites | `659d42a35ffbb2eb5ae1cb8{0-9}` / `5e1c382cf6f48c02113590{01-05}` / `tok_<case>` | lifecycle, OAuth, joins |

Passwords are fixed; TOTP seeds are fixed base32 so codes are computed offline.
### 4.2 Fixture inventory
| Group | Contents |
| --- | --- |
| users | 7 accounts, 2 with TFA, 1 social-only (`password_hash IS NULL`) |
| collections | 15: 3-level nesting, empty, public, 2 shared roots + child, Unicode, depth chain |
| shares/invites | viewer root, member root, explicit child share; reusable, email-bound, revoked, expired invite |
| raindrops | every type × state: trash, duplicates, broken, cache states, reminder, media, file |
| tags/highlights | `API`/`api`, spaces, Unicode, 100-char; 12 colors, max-length text/note, 4 KiB `position`, empty note |
| files | PNG, JPEG, WebP, HEIC optional, PDF, EPUB, MP4, MP3, MD, TXT, zero-byte reject |
| archives | one per cache status: `retry`, `ready`, `failed`, `invalid-origin`, `invalid-timeout`, `invalid-size` |
| backups | 3 ready, 1 running, 1 failed, 1 expired |
| oauth | 2 clients (1 and 2 redirects), revoked token, test token, expired access token |
| misc | 3 recent searches, 1 FCM device, 5 audit rows |
### 4.3 Raindrop state matrix
| Type | States |
| --- | --- |
| `link` | normal, broken, cache `ready`, reminder, no tags |
| `article` | excerpt + note, 100 tags, `content_text` populated |
| `image` / `video` | media/cover/uploaded file; YouTube domain, Range download, cache `invalid-size` |
| `document` / `audio` / `book` | PDF, EPUB, MP3, no cover, title at 1,000 chars |
| Trash / duplicates | 6 in `-99` with `trashed_from`, 2 sharing a canonical URL; canonical + 2 copies (tracking params, `www`, trailing slash); same URL owned by frank must not cluster |
| Edge | empty title/excerpt, 10,000-char note, 2,000-char URL, literal `</-rl-/>` in a URL, percent-encoding, IDN, IPv6 literal |
### 4.4 10k and 100k datasets

`boond seed --profile=10k --seed=0xB00D` `[assumption]`. `TestSeed10kInvariants` asserts, not
assumes: 10,000 active + 500 trashed; 50 collections depth 3 (10 roots, 2 public, 1 viewer, 1
member share); types link 45 / article 25 / image 10 / video 8 / document 6 / audio 3 / book 3;
created over 24 months; 400 tags, 1–8 per item, 60% tagged; 200 items with highlights; 50 with
files; 3% broken; 20 duplicate clusters of 2–4; 5% Unicode. Loaded by `COPY` in < 60 s then
`ANALYZE`. Invariants also check per-collection counts equal `collections.count`, `user_stats`
equals recomputation, no invalid `collection_id`, each shared descendant appears once via the
CTE. `100k` is load-only (100k raindrops, 500 collections).
### 4.5 Unicode and adversarial corpus

`testdata/fixtures/strings.json` feeds unit, contract, parser, export, and XSS tests: NFC vs
NFD; ZWJ emoji, skin tone, flags; Arabic/Hebrew with bidi controls; CJK and 4-byte plane; ZWSP
and BOM (stripped on import); `& < > " '`, `</script>`, `<img src=x onerror=alert(1)>`;
`'; DROP TABLE raindrops;--`, `1 OR 1=1`, `%`, `_`, `\`; `../`, `..\`, `%2e%2e%2f`, NUL;
control characters; invalid UTF-8; limits (1,000-char title, 10,000-char note, 100 tags,
2,000-char query, 255-char domain); 24-hex strings that must not become IDs.
### 4.6 Hygiene

No fixture depends on wall-clock time; no fetch test uses a real host; a profile seeds in one
transaction and fails loudly; fixture secrets are fake and secret-scanned; adding a fixture
updates §4.2 and the invariant test in the same PR.
## 5. Store integration (real PostgreSQL)

One container per binary via `TestMain`; migrations once into `boond_template`; each test gets
`CREATE DATABASE t_<rand> TEMPLATE boond_template` (≈20 ms) so tests parallelise. Everything
runs under `-race`; `pgx` is never mocked.

| Test | Asserts |
| --- | --- |
| `TestMigrationsApplyFromScratch` | clean `up`; `boond migrate --check` exits 0 |
| `TestMigrationsDownUp` | down to zero and up on seeded data; data-loss documented per migration |
| `TestIdentityStartValues` | user 1; collection ≥ 1,000,000; raindrop ≥ 1,000,000,000 |
| `TestCreateRaindropWritesCountTokenAndOutboxInOneTx` | all rows after commit; injected failure leaves none |
| `TestCollectionCountMatchesActiveRows` | direct active only, 50 collections |
| `TestReorderRenumbersContiguously` | unique positions mid-transaction; final 0..n-1 |
| `TestConcurrentMovesSerialize` | 20 goroutines, no lost update, exact counts |
| `TestRecursiveShareInheritance` | max level for parent/child/explicit combinations |
| `TestShareCannotTargetOwner` | invariant 3 enforced |
| `TestSearchVectorWeights` | title > tag > excerpt > note > url > content |
| `TestTagsCaseInsensitiveUnique` | `API` + `api` → one row, one count |
| `TestOutboxDispatcherIdempotent` | double dispatch → one job |
| `TestJobsSkipLockedUnderContention` | 100 jobs, 2 workers, each runs once |
| `TestPermanentDeleteCascades` | highlights/archive/file released, quota decremented once |
| `TestSoftDeletedUserInvisible` | queries and session lookups return nothing |
| `TestQueryPlanUsesIndexes` | `EXPLAIN` shows no large `Seq Scan` at 10k |
| `TestStatementTimeoutTypedError` | timeout surfaces typed, not as a 500 leak |

Store tests assert row state; the contract layer asserts wire shape.
## 6. HTTP API contract suite
### 6.1 Harness

```go
type contractCase struct {
    Name, Method, Path string
    Actor              actor // anonymous | owner | viewer | member | outsider | admin
    Body               any
    WantStatus         int
    WantError          string // "" = success envelope
    WantHeader         map[string]string
    Schema, Golden     string
    Pagination         *paginationCase
}
```

Every case runs under `/v1` and `/rest/v1`; normalized bodies must match byte for byte, so a
difference is an alias bug.
### 6.2 Global assertions
| # | Assertion |
| --- | --- |
| C1 | JSON routes send `application/json; charset=utf-8` |
| C2 | body is a JSON object (OAuth errors excepted) |
| C3 | `result` is boolean and `true` iff status < 400, except `import/url/parse`, `iframeable`, `import/url/exists` |
| C4 | errors have `error` (string or number) and non-empty `errorMessage` with no internals |
| C5 | 401 carries `auth:false`; success omits `auth` |
| C6 | timestamps match `^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z$` |
| C7 | user/collection/raindrop `_id` are JSON numbers; highlight/backup/client IDs are 24 lower-case hex |
| C8 | `Cache-Control: private, no-store` on JSON |
| C9 | `X-Request-ID` echoed when valid, regenerated otherwise |
| C10 | rate-limit headers plus legacy `RateLimit-Remaining` on authenticated responses |
| C11 | `Set-Cookie` only on login, TFA, JWT, social login, logout |
| C12 | exports have exact `Content-Type`, `Content-Length`, `Content-Disposition` |
### 6.3 Route inventory

Each row gets success, readable collaborator/anonymous where applicable, 401, 404, one
validation failure, and the listed special cases.

| Route | Special cases pinned |
| --- | --- |
| `POST /auth/email/signup` | 409 email/username; username regex; password < 8; `"0"` email rejected |
| `POST /auth/email/login` | generic 401; TFA shape; form 303 + cookie; safe/unsafe redirect |
| `POST /auth/email/lost`, `/recover`, `/confirm` | same body for known/unknown; `invalid_token`; confirm idempotent |
| `GET /auth/google`, `/auth/apple`, `/{provider}/native` | 501 `not_configured`; 307 state; `auth:false` + `tfa`; 401 |
| `POST/GET /auth/jwt` | single-use; 400 bad `done_uri`; 302 `?token=` |
| `POST/DELETE /auth/tfa/{challenge}` | 401 wrong code; 423 after 5; 303 form; cancel |
| `GET /auth/logout` | 303 vs JSON; `all` revokes; idempotent |
| `GET/PUT /user` | full private object; config deep-merge keeps unknown keys; groups validation; 400 `email required` |
| `PUT /user/avatar` (POST alias) | 10 MB cap; non-image 422 |
| `GET /user/stats` | `[0,-1,-99]` order; `meta.pro`; duplicates/broken |
| `GET /user/subscription` | `plan:boond`, `pro:true`, never 402 |
| `GET/POST/DELETE /user/tfa` | secret + QR data URI; recovery code once; disable needs code |
| `POST /user/send_email_confirm`, `GET /user/remove` | 429 after 3/hour; HTML confirm, never deletes on GET |
| `GET /user/connect/{provider}` + `/revoke`, `POST .../fcm_device` | 501/307; enabled toggles; FCM token never echoed |
| `GET /user/{name}` | public fields; 404; numeric lookup |
| `GET /oauth/connections`, `GET/POST /oauth/clients`, `POST /oauth/client` | no secret in connections; 24-hex id; URL validation |
| `PUT/DELETE /oauth/client/{id}` + `/revoke` `/icon` `/reset_secret` | owner-only for edit/icon/secret; `/revoke` owner revokes all, connected user revokes self only; redirect change kills codes only |
| `GET/POST /oauth/client/{id}/test_token` | `rdtest_`; stable GET; rotate POST; never expires |
| `GET /oauth/authorize` | 400 HTML bad client/redirect; consent; 303 code + state; deny |
| `POST /oauth/access_token` | code/refresh; Basic; `invalid_grant` shape without envelope |
| `GET /collections`, `/collections/all`, `/collections/childrens` | roots vs all vs children; shared root included; system IDs absent; ordering |
| `GET /collection/{id}` | 404 system; 404 outsider; `parentId` matches `parent.$id` |
| `POST /collection` | slug suffix; `parentId:"root"`; cover string→array; color default; 422 unverified publish |
| `PUT /collection/{id}` | partial; 422 `collection_cycle`; owner-only move; public immediacy |
| `DELETE /collection/{id}` | cascade to Trash; `-99` empties; 400 other system; 403 non-owner |
| `PUT /collection/{id}/cover`, `PUT/DELETE /collections` | 20 MB cap; expanded/sort/view dispatch order; 400 empty; `modified`; > 100 rejected |
| `PUT /collections/merge`, `/clean` | move + delete sources; `to` in `ids` ignored; only truly empty removed |
| `GET /collections/covers`, `/covers/{text}` | 1-hour cache; empty catalog → `items:[]` |
| `GET /collection/{id}/lastAction` | `lastAction` + `version` always; `0` global |
| `GET/POST/DELETE /collection/{id}/sharing` | link vs emails shape; viewer email blanking; leave vs unshare; `too_many_invites` |
| `PUT/DELETE /collection/{id}/sharing/{userId}` | role change; owner self rejected; immediate revoke |
| `GET /collaborators/join`, `POST /collection/{id}/join` | `cId`/`role`; three `Collaborators*` errors; id mismatch |
| `GET /raindrops/{collectionId}` | `0/-1/-99/positive`; `count`; `nested`; `ids`; private-field stripping |
| `GET /raindrop/{id}` | `?html` sanitized; public read; 404 trashed elsewhere |
| `POST /raindrop` | default `-1`; inaccessible 404; link normalization; order insert; future `created` clamp |
| `POST /raindrops` | 1000 accepted; atomic reject; input order; 400 empty |
| `PUT/DELETE /raindrop/{id}` | partial; both counts and tokens on move; tags replace; trash then permanent |
| `PUT/DELETE /raindrops/{collectionId}` | `ids`/`dangerAll` scope; batch tags append; `modified` |
| `PUT /raindrop/file`, `PUT /raindrop/{id}/cover` | `no file` = -1; `file_invalid`; `file_size_limit`; item synthesis |
| `GET /raindrop/{id}/file`, `/cache` | 206 Range, ETag, attachment; `?json=1`; `cache_not_ready`; never public |
| `GET /raindrop/{id}/highlights.{txt,csv}`, `/preview/{id}` | attachment + CSV header; CSP, no scripts |
| `GET /raindrop/{id}/suggest`, `POST /raindrop/suggest` | empty arrays allowed; never AI |
| `GET/DELETE /raindrops/recent/search`, `GET /raindrops/links` | max 20, debounce; `<id></-rl-/><encoded>`, no header/trailer, truncation flag |
| `GET /raindrops/{collectionId}/export.{format}`, `/filters` | content types; filename; 413; alias parity |
| `GET/PUT/DELETE /tags/{collectionId}`, `DELETE /tag`, `GET /tags/recent` | counts, sorts, rename/merge/delete, nested, legacy alias |
| `GET /filters/{collectionId}` | flat shape; eight count objects always; search respected |
| `GET /import/url/parse` | real page fetch: OpenGraph/Twitter/JSON-LD extraction, site-name title cleanup, description tail cleanup, `og:type`/`@type` mapping; path-derived title and empty excerpt when the fetch fails |
| `GET/POST /import/url/exists`, `_iframeable` | `ids` + `duplicates`; `duplicates[].link` = input URL; ids oldest-first; 1000 cap; boolean result |
| `PUT /import/file` (POST alias) | 300 MB; 100k nodes; 120 s; 422 `file_invalid`; tree + counts |
| `GET /backups`, `GET /backup`, `GET /backup/{id}.{format}` | newest first; text/plain vs JSON; owner-only; traversal-safe |
| `GET /healthz`, `/readyz`, `/version` | 200 shapes; 503 with failing checks |
| `GET /favicon/{domain}`, `GET /render/{encodedURL}` | SSRF blocked; 501 `render_not_configured` |
| `/v1/ai/*`, `/rest/v1/ai/*`, `/v2/ai/*`, `/rest/v2/ai/*` | exact 501 body, no outbound call; unknown `/v2/*` → 404 |
### 6.4 Field types

Schemas pin: envelope (`result` bool, `error` string|number, `auth` bool); user (`_id` int,
`pro` bool, `proExpire` null, `password` bool, `files.used` int, `groups[].collections` int[]);
collection (`cover` array ≤ 1, `sort` number, `access.level` 1–4); raindrop (`collectionId` int,
`tags` string[], `type` enum 7, `duplicate` int|null); highlight (24-hex, `color` enum 12);
filters (arrays + eight count objects); OAuth token (`expires_in:1209599`,
`token_type:"Bearer"`). `TestContractIDsAreNumbersNotStrings` walks every body and fails when
an ID key holds a string — the classic int64→string regression.
`TestContractDecodesUnknownFields` proves additive fields are tolerated both ways.
### 6.5 Errors, pagination, auth, headers
| Case | Status / `error` |
| --- | --- |
| malformed JSON, bad enum, missing field | 400 / field name |
| unknown or inaccessible resource | 404 / `not_found` or `-1` — never 403 |
| no session/token | 401 / `unauthorized` + `auth:false` |
| authenticated, insufficient role | 403 / `forbidden` |
| browser cookie write without Origin/Sec-Fetch-Site | 403 / `csrf` |
| native client write with `X-Boond-Client: android` (no Origin, no Sec-Fetch-Site) | 2xx |
| headerless native write by default | 403 / `csrf` |
| duplicate username/email | 409 / `conflict` |
| oversized body/file | 413 / `payload_too_large`, `file_size_limit` |
| cycle, invalid file, unverified publish | 422 / `collection_cycle`, `file_invalid`, `email_unverified` |
| throttled | 429 / `rate_limit` + `Retry-After` |
| AI, billing, provider | 501 / `not_implemented`, `billing_disabled`, `not_configured` |
| dependency down | 503 / `unavailable` |

`TestContractErrorsContainNoInternals` sends 20 malformed bodies per route and rejects any
`errorMessage` containing `pgx`, `sql:`, a filesystem path, `goroutine`, or a stack frame.

Pagination: default 25; `perpage=40` and `50` honoured; `51`/`1000` clamp to 50; `0`/`-1`/`abc`
→ 25 or 400 (pin one); pages disjoint and exhaustive; past-end returns
`{result:true,items:[],count:N}`; equal timestamps tie-break by `_id` so nothing duplicates or
skips; exports ignore pagination. `TestPaginationExhaustive` walks all 200 pages of the 10k
dataset and asserts 10,000 distinct IDs.

| Actor | Own | Viewer share | Member share | Public | Unrelated |
| --- | --- | --- | --- | --- | --- |
| Anonymous | 401 | 401/404 | 401/404 | read, stripped | 404 |
| Owner | full | full | full | full | 404 |
| Viewer | — | read | read | read | 404 |
| Member | — | read | read+write | read+write | 404 |
| Outsider | 404 | 404 | 404 | read if public | 404 |
| Admin | documented admin routes only | | | | 404 |

The matrix is a compile-time table: a route without an entry fails the suite. `access.level` is
asserted in the body for every actor, not just the status.

Headers: JSON as C8–C10; login/TFA/JWT cookies exactly `HttpOnly; Secure; SameSite=Lax;
Path=/` (+ `Domain` when configured) with `Location` on form flows; public pages weak `ETag`,
`public, max-age=60, stale-while-revalidate=300`, CSP; embeds `frame-ancestors *`; media
ETag/`Accept-Ranges`/immutable; exports attachment; all HTML HSTS, `Referrer-Policy`,
`Permissions-Policy`, `nosniff`. `TestContractCookieAttributes` fails on `SameSite=None` or a
non-Secure cookie outside the dev profile — that regression breaks Safari and OAuth redirects.
### 6.6 Route precedence
| Request | Resolves to |
| --- | --- |
| `GET /raindrops/recent/search` / `GET /raindrops/links` | recent searches / extension cache, not collection `recent` or `links` |
| `GET /raindrop/preview/{id}` | preview, not id `preview` |
| `GET /raindrop/{id}/highlights.txt` | export, not raindrop suffix |
| `GET /raindrops/{id}/export.csv`, `/filters` | export / deprecated alias |
| `GET /collections/covers/{text}` | cover search, not collection `covers` |
| `GET /user/{name}` | public profile |
| `GET /{username}/{slug}-{id}/feed` | RSS, not static |
| `OPTIONS /v1/collection` | 204 preflight, not 405 |
| `GET /v2/collection` | 404 envelope |
## 7. Critical behaviour tests
### 7.1 Trash, restore, permanent delete
| Test | Expected |
| --- | --- |
| `TestTrashMovesToMinus99` | `collectionId=-99`, `trashedFrom` set, order cleared, counts and `lastAction` updated |
| `TestTrashSecondDeleteIsPermanent` | row, highlights, archive, file refs removed |
| `TestRestoreToOriginalCollection` / `TestRestoreFallsBackToUnsorted` | count restored and visible; source gone → `-1` |
| `TestTrashExcludedEverywhere` | absent from `0`, search, filters, export, public page, counts; present in `-99` |
| `TestDeleteCollectionCascadesToTrash` | descendants' items in `-99` with correct `trashedFrom` |
| `TestEmptyTrash` | all removed; second call safe `result:true` |
| `TestPermanentDeleteFreesQuotaOnce` | two items one file: delete one keeps usage, delete both frees |
| `TestBatchTrashIsIdempotent` | second batch delete does not permanently delete by accident |
### 7.2 Batch atomicity and ordering
| Test | Expected |
| --- | --- |
| `TestBatchCreate1000Succeeds` | 1000 items, input order, one response |
| `TestBatchCreateAtomicOnOneInvalid` | 999 valid + 1 bad → 400, zero rows, counts unchanged |
| `TestBatchCreateRollsBackAcrossChunks` | injected failure in chunk 3 of 4 leaves nothing |
| `TestBatchUpdateTagsAppendVsSingleReplace` | single replaces, batch appends, `tags:[]` clears |
| `TestBatchDeleteModifiedCount` | equals affected rows, respects `ids` and search scope |
| `TestDangerAllRequiresScope` | rejected without `ids` or `search` unless documented admin path |
| `TestCreateWithOrderShiftsSiblings` | `order = max+1` when absent; contiguous 0..n when present |
| `TestMoveBetweenCollectionsKeepsID` | both counts and tokens updated |
| `TestReorderIdempotentAndContiguous` | repeat-safe; final permutation of 0..n |
| `TestRootOrderComesFromGroups` | `groups[].collections` wins over `sort` |
| `TestCollectionCycleRejected` | self/descendant → 422 `collection_cycle` |
### 7.3 Counts, `lastAction`, `version`
| Test | Expected |
| --- | --- |
| `TestCollectionCountDirectActiveOnly` | excludes descendants and Trash; correct immediately after mutation |
| `TestUserStatsShapeAndOrder` | `[0,-1,-99]`, `meta.pro`, `changedBookmarksDate` = newest relevant token |
| `TestTagAndFilterCounts` | match SQL recomputation including `notag`, `important`, `broken`, `note`, `highlights`, `reminder` |
| `TestReconcilerRepairsDrift` | corrupted counts repaired by `boond reconcile`; nightly job idempotent |
| `TestLastActionChangesOnMutationTable` | create/update/move/trash/restore/tag/share/public toggles bump; reads, failures, 404s do not |
| `TestLastActionSharedCollaborator` | owner and collaborator see the same token |
| `TestLastActionMonotonic` / `TestLastActionAlwaysPresent` | strictly increasing over 100 mutations; fields always emitted |
| `TestVersionChangesOnCollectionUpdate` | changes on update, not on unrelated rows |
### 7.4 Sharing inheritance
| Test | Expected |
| --- | --- |
| `TestParentShareInheritsToChildren` | viewer root → read at depth 3 |
| `TestExplicitHigherRoleWins` / `TestExplicitLowerRoleDoesNotWeaken` | member child + viewer parent → 3; viewer child + member parent → 3 |
| `TestViewerCannotMutate` | 403 on create/update/delete/tag/upload |
| `TestMemberCannotShareOrDelete` | 403; member may upload, tag, leave; `owner_id` stays, `creator_id` = member |
| `TestOwnerUnshareRevokesImmediately` | next request 404, invites revoked |
| `TestRotateInviteInvalidatesOld` | old 403 `CollaboratorsIncorrectToken`, new works |
| `TestReusableLinkAcceptsTwoUsers` | both join |
| `TestEmailInviteBoundToEmail` | wrong user 403, correct user once, reuse 403 |
| `TestInviteLimit100` | 101st pending → 403 `too_many_invites` |
| `TestShareBumpsDescendantTokens` | every descendant token changes |
### 7.5 Public pages and privacy
| Test | Expected |
| --- | --- |
| `TestPublicPageRenders` | 200 HTML, canonical, OG, `robots: index,follow` |
| `TestPublicPageOmitsPrivateFields` | no email, collaborators, archive link, config, `files.used` |
| `TestPublicNotesHiddenWhenConfigured` | `PUBLIC_SHOW_NOTES=false` → note absent, excerpt present |
| `TestPublicDescendantsInheritedByDefault` | child with `public=false` is visible under a public parent (default `inherit`) |
| `TestPublicDescendantsStrictMode` (`BOOND_PUBLIC_DESCENDANTS=explicit`) | private child 404, absent from tree, RSS, sitemap |
| `TestUnpublishImmediate404` | page, feed, sitemap, anonymous API |
| `TestUnverifiedOwnerPage404AndPublish422` | both behaviours |
| `TestAnonymousApiKeyWalk` | recursive key scan finds no private keys |
| `TestRssValidNewest50` / `TestSitemapOnlyPublic` | XML parse, ids, escaping; no unverified/private-root URLs, inherits public descendants by default, `lastmod`, 50k cap |
| `TestEmbedFrameAncestorsOnlyOnShare` | `*` on `/share`, `DENY` elsewhere |
| `TestPublicUrlFormsResolve` / `TestAmbiguousSlug404` | `{slug}-{id}`, `{id}`, `{slug}`, path fallback, subdomain; duplicate public slugs 404 |
### 7.6 Import parsers

Every fixture is parsed twice; both outputs must be byte-identical.

| Test | Fixture / expectation |
| --- | --- |
| `TestImportNetscapeNestedFolders` | depth 4, tags, `<DD>` excerpt, `javascript:` skipped |
| `TestImportNetscapeEntitiesAndUnicode` | entities decoded, emoji intact, no mojibake |
| `TestImportPocketAndInstapaper` | same tree, tags, no invented folders |
| `TestImportCSVQuotedNewlinesAndBOM` | CRLF notes, quoted commas, BOM stripped |
| `TestImportCSVFolderPathNesting` | `a/b/c` → 3 folders |
| `TestImportCSVInvalidRowsSkipped` | counted, valid rows kept, no abort |
| `TestImportTXT` | comments and blank lines skipped, duplicates counted |
| `TestImportJSONPinboardRaindropToby` | href/description/extended/tags/time; collections; lists |
| `TestImportENEXWebClipsOnly` | only notes with a URL, tags, created |
| `TestImportZIPSingleEntry` | inner file parsed, no extraction to disk |
| `TestImportZIPTraversalSymlinkBomb` | 422, no file outside root, memory bounded |
| `TestImportDepthAndNodeLimits` | 422/truncation at limit, no stack overflow or OOM |
| `TestImportUnsupportedAndEmpty` | 422 `file_invalid`; empty → 200 with zero counts |
| `TestImportCountsMatchTree` | `count.*` equals tree walk for every fixture |
| `TestImportURLParseFallbackShape` | 404/timeout/private → exact fallback item with `error` |
| `TestImportURLParseTypeDetection` | image/video/audio/pdf/article → `type` and `media` |
### 7.7 Export and backup formats
| Test | Expected |
| --- | --- |
| `TestExportHTMLRoundTrips` | export → import → same link/title/tag set over 200 items |
| `TestExportHTMLNestedFolders` | `<DL>` nesting matches tree |
| `TestExportCSVHeaderBOMQuoting` | BOM, exact header order, RFC 4180 doubling, embedded newline |
| `TestExportTXTOneURLPerLine` | no header, no trailing blank line, Trash excluded |
| `TestExportZIPManifest` | `bookmarks.html`, `bookmarks.csv`, `files/…`, `highlights.csv`, manifest |
| `TestExportRespectsSearchSortIDs` | selection and order match list endpoint |
| `TestExportContentDisposition` | `raindrops-<collection>-<YYYYMMDD>.<ext>` |
| `TestExportStreamsBoundedMemory` | 10k export peak RSS < 200 MiB, measured |
| `TestExportTooLarge413` / `TestExportAnonymousPublicStripsFields` | cap lowered by env → `export_too_large`; public read has no private keys |
| `TestBackupListDownloadOwnership` | newest first, owner-only 404, `no-store` |
| `TestBackupRetention30` | oldest expired and artifact deleted |
| `TestBackupExcludesFileBytes` | manifest only, no size growth |
| `TestBackupDailyOnlyWhenChanged` | unchanged account → no new row |
| `TestBackupRateLimitOneJob` | second request within 10 min, same message, one job |
| `TestBackupIncludesTrash` | trashed item present with `collection:-99` |
### 7.8 Uploads, covers, files
| Test | Expected |
| --- | --- |
| `TestUploadEachAllowedMime` | 16 allowed types → 200, correct `file.type` and `type` |
| `TestUploadSniffsMagicBytes` | PDF bytes named `.png` → `file_invalid` |
| `TestUploadRejectsExecutableAndSvg` | 422, never served inline |
| `TestUploadPolyglotRejected` | GIF/JS, PDF/ZIP hybrids → 422 |
| `TestUploadSizeAndQuota` | 300 MB + 1 → 413 before read; quota → 413/422 with message, never 402 |
| `TestUploadDedupBySHA256` / `TestUploadNoFileIntegerError` | two rows one object; `{"error":-1,"errorMessage":"no file"}` |
| `TestUploadInaccessibleCollection404` | no cross-collection write |
| `TestCoverVariantsAndMetadata` | 1200×630 + 400×400, EXIF stripped, media prepended once |
| `TestCoverExifOrientation` / `TestAvatarSquare512` | rotated JPEG upright; avatar 512×512 WebP |
| `TestFileDownloadRangeAndETag` | 206 + `Content-Range`; `If-None-Match` → 304 |
| `TestFileDownloadAccess` | anonymous 401/404; public collection 200; deleted file 404 |
| `TestMediaPathTraversal` | encoded variants → 404/400 |
| `TestCaseStatusTransitions` | `retry→ready/failed/invalid-*`; cache object matches archive row; `cache_not_ready` 404 |
| `TestCacheNeverPublic` | anonymous on public item → 401/404 |
### 7.9 OAuth
| Test | Expected |
| --- | --- |
| `TestOAuthAuthorizationCodeFlow` | authorize → consent → code → token → `/user` |
| `TestOAuthRedirectExactMatch` | prefix/wildcard rejected; 400 HTML, no `Location` |
| `TestOAuthCodeSingleUseAndExpiry` | replay and clock +60 s → `invalid_grant` |
| `TestOAuthPKCES256` | match succeeds; wrong or missing verifier fails; `plain` rejected |
| `TestOAuthRefreshRotation` | old refresh invalid immediately; replay `invalid_grant` |
| `TestOAuthClientAuth` | Basic and body; wrong secret `invalid_client` |
| `TestOAuthStateEchoOptional` / `TestOAuthScopeAcceptedAndIgnored` | echoed when sent, absent state works; scope ignored |
| `TestOAuthUnsupportedGrant` | `unsupported_grant_type` |
| `TestTestTokenNeverExpires` | `rdtest_` valid after 14 days of clock advance |
| `TestRevokeClientKillsTokensAndCodes` | 401 and `invalid_grant` |
| `TestOAuthClientOwnership` | other owner 404 on update/delete/reset/icon |
| `TestConsentCSRFAndEscaping` | missing token 403; client metadata escaped |
### 7.10 TOTP, JWT, CSRF, CORS, rate limits
| Test | Expected |
| --- | --- |
| `TestTFAEnrollSecretAndQr` | base32, `data:image/png;base64,`, `otpauth://` params |
| `TestTFALoginChallengeNoSession` | `tfa` string, no cookie |
| `TestTFAWindow` | t0, t0±30 s succeed; ±60 s fail |
| `TestTFAReuseSameStepRejected` | second identical code 401 |
| `TestTFARecoveryCodeSingleUse` | works once |
| `TestTFAFiveFailuresLock` | 423/429, still locked for 15 min |
| `TestTFADisableRequiresCode` | wrong code cannot disable; clears secret and codes |
| `TestTFASecretEncryptedAtRest` | DB column is not the base32 secret |
| `TestJWTHandoffAndReplay` | 302 `?token=`, cookie; replay 401; expiry/aud/signature 401 |
| `TestJWTMintRequiresSession` | no cookie → login redirect, never a token |
| `TestDoneURIAllowlist` | `rnio:`, `raindrop:`, `rniomacsafari:`, https app accepted; `javascript:`, `data:`, `file:`, `ftp:`, credentials, `//evil` rejected |
| `TestCSRFNativeClients` / `TestCSRFNativeLegacyOptOut` / `TestExtensionCSRF` | android/ios marker accepted; headerless rejected by default; legacy opt-out accepted; browser cross-site/null/evil origin rejected; extension marker accepted; bearer exempt |
| `TestCORSMatrix` | 204 + `Max-Age: 600`; never `*` with credentials; disallowed origin gets no ACAO; exposes ETag/Location/rate-limit |
| `TestRateLimitMatrix` | bearer 120, cookie 600, anonymous 120/IP; headers and `Retry-After`; OPTIONS/healthz exempt; per-user isolation |
| `TestLoginRateLimitPerIPAndAccount` | 20/5 min per IP, 10/15 min per account, generic message |
## 8. Security tests

Hostile client, real HTTP, real DB; corpora in `testdata/security/`.
### 8.1 SSRF
| Vector | Expected |
| --- | --- |
| `127.0.0.1`, `[::1]`, `0.0.0.0`, `[::]` | blocked |
| `169.254.169.254/latest/meta-data/`, `fd00:ec2::254` | blocked |
| `10/8`, `172.16/12`, `192.168/16`, `100.64/10` | blocked |
| `2130706433`, `0x7f.1`, `0177.0.0.1`, `[::ffff:127.0.0.1]` | blocked after canonicalization |
| public DNS resolving private; resolver flip (rebinding) | blocked after resolution; pinned IP used |
| 302 → metadata; 6 redirects; redirect to `file:` | stopped at the hop |
| `file:`, `gopher:`, `ftp:`, `dict:`, userinfo URL, port 22 | rejected before dial |
| > 5 MiB metadata, > 70 MB archive, > 1 MB favicon | truncated, bounded memory |
| `BOOND_FETCH_ALLOW_PRIVATE=true` | documented intranet exception |

`TestSSRFRouteMatrix` covers `import/url/parse`, `iframeable`, `favicon`, `render`, archive,
broken-link, and screenshot jobs, so a new fetch site cannot bypass `SafeFetcher`.
### 8.2 XSS, SQLi, traversal

XSS payloads are `<script>`, `<img onerror>`, `<svg onload>`, `javascript:` href,
`data:text/html`, mXSS (`<noscript><p title="</noscript><img src=x onerror=…>">`),
`</textarea><script>`, CSS `expression()`, bidi overrides, applied to title, note, excerpt,
collection description, highlight text/note, OAuth metadata, article HTML, filenames, and the
login error echo. Assertions: no `<script` in public pages or previews; handlers stripped; CSP
without `unsafe-eval`; `?html=1` sanitized again on read (inject hostile HTML directly into the
DB); SVG never inline; `nosniff` everywhere.

SQLi payloads (`' OR 1=1--`, `' UNION SELECT email FROM users--`, `'; SELECT pg_sleep(5)--`,
`%`, `_`, `\`, `1e3`, `-1abc`) go into `search`, `sort`, `page`, `perpage`, `ids`, path IDs,
`tag`, `replace`, `tagsSort`, `folder`, backup ID, `client_id`, join token. Assertions: no 500
or `pgx` text; no cross-user data; `pg_sleep` not executed (< 1 s); `sort` allowlist falls back
to `-created`; IDs never coerced; 65 terms or 2,001 chars → `query_too_complex`; `LIKE`
wildcards escaped; unit test proves the query builder emits only `$n` for attacker text.

| Vector | Expected |
| --- | --- |
| filename `../../etc/passwd`, `..\..\win.ini`, `%2e%2e%2f`, NUL | opaque key, sanitized name, nothing outside root |
| zip `../x`, absolute path, `C:\x`, symlink | 422, nothing written |
| zip 100,001 entries, 2 GiB expanded, 1000:1 ratio, nested bomb | 422 before extraction |
| backup ID `../..`, `.`/`..`, 10,000 chars; media key traversal | 400/404 |
| 50 MP + 1 image; PDF with JS; EPUB XXE | 422 or attachment-only; no entity resolution |

`TestUploadAbuseMemoryCeiling` runs the corpus under a 512 MiB limit.
### 8.3 IDOR, sessions, redirects, leakage

`TestIDORMatrix` requests every resource class by ID as a non-owner: raindrops, collections
(including shared descendants), highlights, backups, files, OAuth clients, tags/filters, invite
tokens. Every case is 404 (never 403) with no field echo; a 403 fails the test because it
confirms existence. `TestIDORBodyDiff` requires the error body to be byte-identical to the
unknown-ID body after masking.

| Test | Expected |
| --- | --- |
| `TestSessionRotatedOnLoginAndTFA` | pre-login session row deleted; new id |
| `TestSessionCookieAttributes` | HttpOnly, Secure, Lax, Path, optional Domain |
| `TestSessionRevokedOnPasswordChange` / `OnDeletion` | other sessions and refresh tokens dead, current survives; all dead on deletion |
| `TestSessionTimeouts` | 30 d idle, 180 d absolute |
| `TestOpenRedirectMatrix` | `redirect`, `done_uri`, `redirect_uri`: `//evil`, `/\evil`, `%2f%2fevil`, `https://app.example.com.evil.com`, `javascript:`, `data:` rejected |
| `TestLogsContainNoSecrets` | no password, cookie, bearer, TOTP, client secret, invite token |
| `TestErrorBodiesContainNoSecrets` | 401/500 bodies carry no token, email, or SQL |
| `TestJoinPageReferrerPolicy` | `no-referrer`, no third-party resources |
| `TestTokensHashedAtRest` | DB scan finds no plaintext `rdt_`/`rdr_`/`rdtest_`, session, invite, or code |
| `TestTokenPrefixes` | documented prefixes, `rdtest_` for test tokens |
## 9. Client-driven conformance

Stack: Compose test stack (§13) with the `conformance` profile. Web: Playwright Chromium,
Firefox, WebKit on the patched build. Extension: persistent context with the unpacked Chromium
extension (Firefox via `web-ext`). Desktop: Playwright `_electron`, protocol handler stubbed.
Android: Appium/UiAutomator2 on API 34 with the patched APK. Network via Playwright routing or
mitmproxy. Artifacts: trace, video, HAR, server logs, screenshots.

| # | Journey | Key assertions |
| --- | --- | --- |
| W1 | login/logout | form POST, 303, cookie, `/user`, `/my/0` |
| W2 | create bookmark | `POST /raindrop`, parse completes, item appears |
| W3 | edit and tag | `PUT`, tag chips, `lastUpdate` |
| W4 | search operators | `#tag`, `type:`, `created:>`, sidebar counts |
| W5 | trash/restore | delete → Trash → restore, counts update |
| W6 | sharing | invite link, second user joins, roles enforced |
| W7 | upload | 10 MB PDF, file card, download, `file:true` |
| W8 | export | four formats download and parse |
| W9 | archive | `ready`, open, `?json=1`, download |
| W10 | public page | publish, anonymous view, no private fields, unpublish 404 |
| W11 | highlights / reminders | CRUD plus `.txt`/`.csv`; set/clear, `reminder:true` |
| W12 | bulk select / tree | batch tag/delete/move with `modified`; child create, reorder, reload order |
| E1–E5 | extension | cookie login; save current page; `raindrops/links` badge; highlight sync; omnibox `sort=score` with `highlight.title` |
| D1–D3 | desktop | JWT handoff; multipart upload; deep link to item |
| A1–A6 | Android | email login; native Google; native Apple; list/search/edit; upload + `preview?platform=android`; FCM registration |

Network assertions per journey: correct host and prefix; correct method and content type; real
client field shapes (`collectionId` + `collection.$id`, `pleaseParse`, `ids`, `dangerAll`);
envelope and `auth:false`; no unexpected endpoint (allowlist diff); cookies sent and `Origin`
set on unsafe requests; rate-limit headers visible without retry storms; `perpage=40` and all
`sort` values accepted.

Smoke suite (12 checks, < 5 min, every deploy and as the Compose acceptance test):
health/ready/version; signup→login→`GET /user`; collection→raindrop→list count 1; search hit and
empty Trash; 1 MB PDF upload/download identical; CSV export header; public page 200 with no
email; OAuth test token works; `raindrops/links` contains `</-rl-/>`; AI path 501 and
`/v2/unknown` 404; static app index or redirect; verification email arrived in MailHog.
## 10. Load and performance

Targets on the A10 runner: Postgres local, storage local, one API + one worker, 5-minute steady
state after 10 s warmup.

| Scenario | Data | p95 | p99 | Errors | Throughput |
| --- | --- | --- | --- | --- | --- |
| list collection page | 10k | 150 ms | 300 ms | < 0.1% | 300 rps |
| list all (`0`) | 10k | 180 ms | 350 ms | < 0.1% | 250 rps |
| search common term | 10k | 250 ms | 500 ms | < 0.1% | 150 rps |
| search rare term | 10k | 120 ms | 250 ms | < 0.1% | 250 rps |
| filters aggregate | 10k | 400 ms | 800 ms | < 0.1% | 60 rps |
| search + filters | 100k | 800 ms | 1.5 s | < 0.1% | 30 rps |
| create raindrop | 10k | 250 ms | 500 ms | < 0.1% | 40 rps |
| batch create 1000 | 10k | 3 s | 5 s | 0% | 1 rps eq |
| export CSV 10k streamed | 10k | 10 s total | — | 0% | 2 concurrent |
| `raindrops/links` 100k | 100k | 4 s total | — | 0% | 1 concurrent |
| public page SSR | 10k | 300 ms | 600 ms | < 0.1% | 60 rps |
| mixed 80/20 soak 30 min | 10k | 300 ms | 700 ms | < 0.1% | 200 rps |

Ceilings: API and worker RSS < 512 MiB, pool saturation < 90%, no `statement_timeout` storm.

Scenarios: `list-10k`, `list-all-10k`, `search-10k` (8 real queries), `filters-10k`,
`search-100k`, `write-mix` (40 create / 40 update / 10 delete rps, counts exact afterwards),
`batch-1000`, `jobs-concurrency` (500 parse + 200 archive, one execution per job, outbox
drained), `export-10k`, `public-page` (ETag 304 ratio > 80%), `rate-limit-429` (no error
amplification), `soak-30m` (memory growth < 10%, no goroutine leak).

Rules: k6 thresholds are asserted in-script so a run fails rather than reports; each scenario
seeds its own database; never share a stack with other suites; results stored under
`test/load/results/<sha>/` with a Grafana snapshot; > 20% regression versus the previous release
blocks unless waived in the release issue. `vegeta` covers constant-rate abuse and slow-client
behaviour. A missed target must attach CPU/heap pprof and `pg_stat_statements` top 10, and a
before/after comparison from the same runner.
## 11. CI pipeline
| # | Stage | Representative command | Timeout | Blocks |
| --- | --- | --- | --- | --- |
| 1 | format/tidy | `gofmt -l`, `go mod tidy -diff` | 1 min | all |
| 2 | lint | `golangci-lint run` (errcheck, govet, staticcheck, gosec, bodyclose, sqlclosecheck) | 5 min | all |
| 3 | vet | `go vet ./...`, `staticcheck ./...` | 4 min | all |
| 4 | vuln | `govulncheck ./...` | 4 min | merge |
| 5 | migrations | container: up, down 1, up, `--check` | 4 min | merge |
| 6 | unit | `go test -race -shuffle=on ./internal/...` (4 shards) | 8 min | all |
| 7 | store | `go test -race ./internal/store/...` (4 shards) | 10 min | all |
| 8 | contract | `go test ./internal/httpapi/... -run TestContract` | 8 min | all |
| 9 | e2e + security | `go test ./test/e2e/... ./test/security/...` | 15 min | merge |
| 10 | build | `CGO_ENABLED=0 go build`, linux/windows/darwin | 5 min | merge |
| 11 | container | build, `trivy --severity HIGH,CRITICAL`, syft SBOM | 8 min | release |
| 12 | smoke + conformance + load + fuzz | §9 smoke, §9 journeys, §10, §12 | 30–90 min | release, nightly |

PRs run 1–3, 5–8 and the security subset; `release/*` runs everything. Golden, schema, or
fixture changes need `contract-change` and a second reviewer. Image scan fails on fixable
HIGH/CRITICAL; unfixed findings get an expiry date. CI never uses `-short`. A log-redaction
check asserts secrets never appear in build output.

Flaky policy: a test failing twice in 14 days without a code change is quarantined with
`//go:build !flaky`, a `flaky` label, and the failing seed/artifact link. Quarantine expires in
5 business days, after which the test is rewritten or deleted; a quarantined test covering a
release-gate route blocks the release instead. Retries are allowed only for labelled
infrastructure failures, never business assertions. `time.Sleep` is a review blocker (use
`WaitForJob`, channels, or the fake clock). Seeds are printed and reproducible; nightly pass
rates are tracked and any test above 2% flake is auto-quarantined. Deleting a test requires a
note saying which layer now covers the risk.

Artifacts: JUnit XML, coverage profile and HTML, golden diffs, SBOM and scan report, k6 JSON,
Playwright traces/videos, Appium and server logs with request IDs, plus the seed and frozen
clock for every failure — a failing run must be diagnosable from artifacts alone.
## 12. Coverage, mutation, fuzzing
| Package | Line | Branch | Note |
| --- | --- | --- | --- |
| `internal/policy` | 95% | 100% role/ownership branches | a missed branch is an IDOR |
| `internal/domain` (trash, counts, ordering, sharing) | 90% | 90% | critical invariants |
| `internal/search` | 90% | 90% | parser corpus drives it |
| `internal/import`, `internal/export` | 85% | 80% | golden fixtures |
| `internal/httpapi` | 80% | 75% | contract suite contributes |
| `internal/store`, `internal/jobs` | 75% | 70% | integration and idempotency |
| overall | 70% | — | ratchet: no PR drops > 0.5% |

Generated code, `main` wiring, and mocks are excluded. Coverage is measured against the merge
base and posted on the PR. 100% is not a goal: untested error branches are acceptable only when
contract-unreachable.

Mutation testing: `gremlins` on `internal/policy` nightly (≥ 85%), on trash/counts and the
search parser weekly (≥ 70%), whole repo at release (informational). A surviving mutant in
policy or trash is a missing test and blocks the release; survivors in formatting code are
recorded and ignored. Budget 30 minutes over unit + store suites.

| Fuzz target | Invariant |
| --- | --- |
| `FuzzSearchQueryParser` | no panic; AST round-trips; 64-term and 2,000-char caps |
| `FuzzURLNormalizer`, `FuzzDuplicateKey` | idempotent; documented collisions hold |
| `FuzzNetscapeHTML`, `FuzzCSVImport`, `FuzzJSONImport`, `FuzzENEX` | no panic or OOM; depth/node caps; deterministic tree; no XXE |
| `FuzzZIPReader` | traversal and bomb caps enforced, no writes |
| `FuzzHTMLSanitizer` | no script or handler in output |
| `FuzzOAuthParams`, `FuzzHighlightPosition` | no open redirect, no panic; position validated, never executed |

Crashers are minimised, committed to `testdata/fuzz/`, and become a regression test in the same
PR. Nightly runs 10 minutes per target; a new crasher blocks release. A fuzz target that stops
reaching its parser branch is treated as a broken harness.
## 13. Seeding a disposable stack
| Service | Purpose |
| --- | --- |
| `postgres:16-alpine` (tmpfs) | DB and template database |
| `minio` (optional profile) | S3 parity |
| `mailhog` | verification, reset, backup mail |
| `boond` | serve + workers |
| `origin` (nginx/httpd) | parse, archive, favicon fixtures |
| `toxiproxy` | DB/network failure injection |

`compose.test.yaml` is the only supported local and CI topology and never mounts host data, so
`down -v` is always a clean slate.

Bring-up: `docker compose -f compose.test.yaml up -d --wait` → `boond migrate` (< 30 s) →
`boond seed --profile=fixtures --seed=1` `[assumption]` → create `boond_template` → export
`BOOND_DATABASE_URL`, storage vars, `BOOND_PUBLIC_URL=http://127.0.0.1:8080`,
`BOOND_ALLOWED_ORIGINS`, empty `BOOND_COOKIE_DOMAIN`, small `BOOND_RATE_*`,
`BOOND_FETCH_ALLOW_PRIVATE=false`, `BOOND_SCREENSHOTS=off` → smoke suite → `down -v` after. A
leftover volume invalidates the next run.

Isolation: store tests clone the template; contract/API tests truncate and re-seed per package
then freeze the clock; e2e uses one Compose project per shard with unique DB name and port; jobs
run in-process with a 50 ms poll interval (or the handler directly, each asserted once per job
kind); outbound HTTP goes only to `origin`/`FakeOrigin` and CI denies other egress.

Failure injection pairs each fault with a test: `TestReadyzFailsWhenDBDown`,
`TestUploadCompensatesOnCommitFailure`, `TestArchiveRetryThenReady`,
`TestGracefulShutdownRequeuesJob` (SIGTERM drains in-flight requests and re-queues without
duplicate side effects).
## 14. Release gates and checklist
| # | Gate | Threshold |
| --- | --- | --- |
| G1 | unit + store + contract | 100% pass under `-race`, no unexplained skips |
| G2 | contract goldens | no unapproved diff; alias parity green |
| G3 | coverage | §12 targets met, no package down > 0.5% |
| G4 | security | all pass; zero high/critical `govulncheck`; no open IDOR/SSRF/XSS |
| G5 | migrations | fresh up, down/up, `--check`, 10k-data migration < 60 s |
| G6 | compose smoke | §9 green on a clean stack |
| G7 | conformance | W1–W12, E1–E5, D1–D3, A1–A6 on release-candidate builds |
| G8 | performance | §10 targets, no > 20% regression |
| G9 | fuzz | 10 min per target clean for the release SHA |
| G10 | container | builds, scans clean for fixable HIGH/CRITICAL, SBOM published |
| G11 | docs | `docs/` untouched by code PRs unless a spec change is approved; divergences in release notes |
| G12 | observability | `/metrics` counts requests, jobs, errors; a synthetic failure increments them |

Waivers need a written justification, an owner, and an expiry in the release issue. Security and
IDOR waivers are never allowed.

- [ ] G1–G12 green on the release SHA, artifacts linked.
- [ ] `go test -race -count=1 ./...` clean on that SHA, not a cached pass.
- [ ] Golden diffs reviewed line by line; each maps to an approved spec line.
- [ ] §4 fixture and schema counts match `boond seed --verify`.
- [ ] Rate limits, body limits, and quotas tested at non-default values.
- [ ] AI paths 501; logs show zero outbound AI calls.
- [ ] Fresh signup has `pro:true`; `GET /user/subscription` returns the free-Pro object.
- [ ] Public page audit: no email, collaborator, archive, config, or note leakage.
- [ ] Export and backup artifacts opened and re-imported by hand.
- [ ] Trash lifecycle verified on the 10k dataset with exact counts.
- [ ] SSRF suite re-run with rebinding and metadata-redirect cases.
- [ ] Log scrubbing verified on a real login + TFA + OAuth + upload session.
- [ ] Fresh-machine Compose (no volumes, no cached images) passes smoke.
- [ ] Desktop handoff on Windows/macOS/Linux; Android on API 34 emulator.
- [ ] Flaky quarantine empty for gate suites.
- [ ] Load results compared with the previous release; regressions explained or fixed.
- [ ] Migration rehearsed on 100k rows with `CREATE INDEX CONCURRENTLY`.
- [ ] Rollback rehearsed: previous image plus migration-down path.
- [ ] Release notes list deliberate divergences (required email, remove confirmation, private descendants) and client patch needs.
- [ ] Runbook links dashboards, the smoke suite, and restore procedure.

| Role | Confirms | Signature |
| --- | --- | --- |
| API owner | §6 contract, aliases, error matrix | |
| Store owner | §5 transactions, migrations, reconciler | |
| Security owner | §8 suites, secret scan, token handling | |
| Client owner | §9 on all four clients | |
| Performance owner | §10 targets and regression comparison | |
| Release manager | gates, checklist, rollback rehearsal | |

The release is spec-complete only when SPEC §17's nine acceptance criteria each map to at least
one green automated test in this chapter; any criterion resting on a manual check is named in
the checklist with the person who performed it.
| `TestDoneURIAllowedDesktopSchemes` / `TestBearerTokenCannotEscalate` | configured `rnio://` accepted, `javascript:`/`data:`/`file:`/`ftp:`/other hosts rejected; `GET /auth/jwt` and `POST /oauth/authorize` with a bearer token return 403 `session_required` |
| `TestIntegrationMergeRejectsDescendant` | `to` inside a source subtree is 400 and keeps both collections plus their bookmarks; a sibling merge still reports `modified` |
| `TestIntegrationViewerCannotBatchDelete` | a viewer's `DELETE /raindrops/{collectionId}` is 403 and the bookmark survives (batch delete must write-check per item) |
| `TestMediaKeyOwnedBy` | `deleteMedia` only removes blobs under the caller's own `<kind>/<userID>/` prefix |
| `TestParseBackupJSONRejectsCycles` / `TestParseBackupJSONRejectsExcessiveDepth` / `TestCollectImportCountsStopsOnCycle` | duplicate ids, self-parent and cyclic parent links are 422; a node wired to itself cannot recurse forever |
| `TestLooksLikeBackupManifest` | the plain export `manifest.json` (`{"count":N}`) is not treated as a backup |
| `TestIntegrationBackupIncludesTrash` | a bookmark moved to Trash still appears in the generated `backup.json` |
| `TestMatchTOTPStepIsStableAcrossSkew` | a code from step X reports step X at X and at X+1 (so the replay is rejected) and no longer matches beyond the skew window |
| `TestNormalizeURLKeepsIPv6Brackets` | `[::1]` and `[2001:db8::1]:8080` keep brackets and re-parse cleanly |
| `TestSanitizeFilenameHandlesLongExtensions` | 400-byte extension cannot panic the slice; path components stripped |
| `TestHashedRateKeyIsBounded` | limiter keys are fixed size for megabyte input and still distinguish values |
| `TestPageOffsetDoesNotOverflow` | `MaxInt` page never yields a negative OFFSET |
| `TestIntegrationHighlightsAreScoped` | a collaborator sees no highlights on a shared bookmark and cannot delete the author's highlight by id |
| `TestIntegrationTagListDoesNotLeak` | `GET /tags/0` lists only the caller's Unsorted tags |
| `TestCanonicalURIEncodesSubDelimiters` | `$&()=:` in an object key are percent-encoded in the SigV4 canonical URI |
| `TestPublicIPRejectsNAT64AndSixToFour` | NAT64/6to4 literals rejected, a real public IPv4 accepted |
| `boond version` / `boond --help` | answer without loading config or connecting to PostgreSQL |
| `TestOpenAPIPathsAreServed` | every path in openapi.json is a registered router route |
| `TestIntegrationAdminSecurityActions` | admin user list exposes `tfaEnabled`/`activeSessions`; `POST /admin/api/users/{id}/tfa-reset` lets the user log in with password only; `revoke-sessions` kills an existing cookie; a non-admin gets 401 |
| `TestIntegrationBackupRestoreKeepsRichFields` | a backup of an item with type/media/reminder/order/tags restores all of them, and a tampered backup.json is rejected |
| `TestVerifyBackupChecksum` / `TestParseBackupJSONRestoresRichFields` | sha256 checksum round trip (tamper detected, checksums optional) and rich fields survive parsing |
| `TestIntegrationListBatchesTagsAndHighlights` | every row of a page carries the same tags/highlights as `GET /raindrop/{id}` (batched loaders, no N+1) |
| `TestIntegrationSearchMatchesPartialAndFullWords` | full word hits the tsvector index, partial word/link still match, and `%` is treated literally |
