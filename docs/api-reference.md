# Boond API reference

This chapter is the field-level contract. Base path is either `/v1` or `/rest/v1` on
the API origin; both MUST behave identically. OAuth endpoints are also available at
`/oauth/*`. See [`../SPEC.md`](../SPEC.md) §§4–8 for normative rules.

All examples omit the `result:true` field only where noted. Errors follow
`{"result":false,"error":…,"errorMessage":…}`.

## 1. Common request behaviour

| Item | Rule |
| --- | --- |
| JSON | UTF-8, `Content-Type: application/json` |
| Forms | `application/x-www-form-urlencoded` accepted for login/2FA |
| Uploads | `PUT` + `multipart/form-data` |
| Auth | `Authorization: Bearer …` or session cookie |
| Cookies | `credentials: include`, `SameSite=Lax` |
| Timestamps | RFC 3339 UTC with 3 fractional digits out |
| Unknown JSON fields | Ignored on input; never rejected |
| Unknown output fields | Allowed; clients must ignore them |
| Pagination | `page` zero-based; `perpage` max 50 |
| Rate limit | 120/min bearer, 600/min cookie; headers in §1.1 |

### 1.1 Rate-limit headers

Every authenticated JSON response includes:

```
X-RateLimit-Limit: 120
X-RateLimit-Remaining: 119
X-RateLimit-Reset: 1767225600
RateLimit-Remaining: 119
```

The last alias exists because the documentation uses both spellings. A 429 response
includes `Retry-After` and a standard JSON error.

### 1.2 Error codes used by Boond

| HTTP | `error` examples | When |
| --- | --- | --- |
| 400 | `validation`, `view`, `ids`, `no_file`, `bad_authorization_code` | malformed/invalid input |
| 401 | `unauthorized` + `auth:false` | missing/expired session or token |
| 403 | `forbidden`, `csrf`, `CollaboratorsIncorrectToken` | authenticated but not allowed |
| 404 | `not_found`, `-1` | missing/inaccessible resource |
| 409 | `conflict` | unique username/email, duplicate share |
| 413 | `file_size_limit`, `payload_too_large` | size limits |
| 422 | `collection_cycle`, `file_invalid` | semantic failures |
| 429 | `rate_limit` | throttled |
| 500 | `internal` | unexpected |
| 501 | `not_implemented`, `billing_disabled` | AI/billing/unsupported provider |
| 503 | `unavailable` | dependency down |

`error` is a JSON string or number; decode into `any`. Never assume a string.

---

## 2. Authentication

`GET /auth/config` returns boolean `signupEnabled` and `inviteRequired`.
Only a successful configuration response establishes registration policy.
When it is unavailable, clients offer retry and keep sign-in available.

### 2.1 `POST /auth/email/signup`

Public. JSON:

```json
{"name":"alice","email":"alice@example.com","password":"correct horse battery staple","recaptcha":"optional"}
```

- `name` username, unique, 1–64, `[A-Za-z0-9][A-Za-z0-9_-]*`.
- `email` required, normalized lowercase, unique.
- `password` min 8.
- `recaptcha` accepted and ignored in self-hosted Boond unless
  `BOOND_RECAPTCHA_SECRET` is configured; then verify with Google.
- The shared client sends `email || "0"` when the field is empty
  (`app:src/data/sagas/user.js#L129`); Boond MUST reject the literal `"0"` (and any
  non-email) with 400 `email_required`. Remove the `|| "0"` fallback in the client
  patch.
- Creates user, default config, default group, sends verification email.
- Response: `{"result":true,"user":{…}}`; 409 if email/username taken.
- The web client immediately calls login after signup.

### 2.2 `POST /auth/email/login`

Accepts JSON or form. Fields: `email` (email or username), `password`, optional
`redirect`, optional `recaptcha`.

JSON success sets the session cookie and returns:

```json
{"result": true}
```

With TFA enabled:

```json
{"result": true, "tfa": "eyJhbGciOi…"}
```

The challenge is a signed, 5-minute, single-use token; no session is set.

Form success returns `303 See Other` with `Location` = validated `redirect` or the app
URL, and `Set-Cookie`. Form errors return `303` to the login page with `?error=…`
(the UI reads this query). JSON errors return 401 with the standard envelope.

Rate limit failures use 429; do not reveal whether the account exists.

### 2.3 `POST /auth/email/lost`

`{"email":"…"}`. Always returns `{"result":true}` after a short constant delay. If the
account exists, send a reset link valid for 1 hour, single-use. Never reveal existence.

### 2.4 `POST /auth/email/recover`

`{"token":"…","password":"…"}`. Verifies the reset token, updates the password hash,
revokes all sessions and refresh tokens, returns `{"result":true,"email":"…"}`.
Invalid/expired token: 400 `{"result":false,"error":"invalid_token"}`.

### 2.5 `POST /auth/email/confirm`

`{"token":"…"}`. Marks `emailConfirmed=true`, returns `{"result":true}`. Reuse returns
the same success (idempotent). Invalid token: 400.

### 2.6 `GET /auth/logout`

Query: `no_redirect` (presence), `all` (presence or `all=true`).

- Revokes the current session; with `all`, revokes every session and refresh token for
  the user.
- Clears the cookie.
- Without `no_redirect`, 303 to `BOOND_APP_URL/account/login`; with it, JSON
  `{"result":true}`.

### 2.7 `GET /auth/jwt?done_uri=…`

Requires a cookie session. Validates `done_uri` against the allowlist, mints a
short-lived login JWT (`aud:"boond-login"`, 60 s, `jti`), and 302/307 redirects to:

```
<done_uri>?token=<jwt>
```

If `done_uri` already has a query string, append with `&`. On invalid `done_uri`, 400.

### 2.8 `POST /auth/jwt`

`{"token":"<jwt>"}`. Verifies signature, `aud`, `exp`, and single-use `jti`. Sets a
session cookie and returns `{"result":true,"user":{…}}`. Invalid/expired/reused: 401.

### 2.9 `GET /auth/google`, `GET /auth/apple`

Query: `redirect` (app-relative or allowlisted absolute). Start the provider OAuth
flow with `state` carrying the redirect and a CSRF nonce. The provider redirect URI is
`/auth/google/callback` or `/auth/apple/callback`; the callback validates state,
finds/creates the user, sets the session cookie, and 303 redirects to the app.
Register these callback URLs in the provider console.

Response for an unconfigured provider:
`501 {"result":false,"error":"not_configured","errorMessage":"google login is not configured"}`.

### 2.10 `GET /auth/{provider}/native`

Native mobile login. `provider` ∈ `google`, `apple`.

- Google: `?access_token=…`; verify the token with Google's tokeninfo/userinfo
  endpoint; require a verified email.
- Apple: `?code=…&identity_token=…&display_name=…`; verify the identity token with
  Apple's JWKS, validate `aud`/`iss`/`exp`; exchange the code if needed.
- Response: `{"result":true,"auth":true}` and a session cookie, or
  `{"result":true,"auth":false,"tfa":"…"}` if TFA is enabled.
- On failure: 401 with `auth:false`.

### 2.11 `POST /auth/tfa/{challenge}`

`{"code":"123456"}` or form `code`. Verifies TOTP or recovery code, marks challenge
used, sets session cookie, and:

- JSON: `{"result":true}`
- Form (`application/x-www-form-urlencoded`): 303 to `redirect` (validated) or app,
  with the session cookie set.

Invalid code: 401; 5 failures lock the challenge for 15 minutes.

### 2.12 `DELETE /auth/tfa/{challenge}`

`{"code":"…"}` or form `code`. Verifies TOTP/recovery, disables TFA for the challenge's
user, revokes the challenge, and returns `{"result":true}` **without creating a
session**. This is the "disable 2FA while logging in" flow. Form callers get a 303 to
the app. Wrong code: 401.

---

## 3. User

### 3.1 `GET /user`

Returns the full private user object:

```json
{
  "result": true,
  "user": {
    "_id": 32,
    "name": "alice",
    "fullName": "Alice Example",
    "email": "alice@example.com",
    "email_MD5": "…",
    "emailConfirmed": true,
    "avatar": "https://…",
    "password": true,
    "pro": true,
    "proExpire": null,
    "registered": "2024-01-01T00:00:00.000Z",
    "lastUpdate": "2026-01-01T00:00:00.000Z",
    "files": {"used": 0, "size": 100000000000, "lastCheckPoint": "…"},
    "groups": [{"_id":"g1","title":"My Collections","hidden":false,"sort":0,"collections":[1000001]}],
    "config": {…},
    "tfa": {"enabled": false},
    "google": {"enabled": false},
    "apple": {"enabled": false},
    "dropbox": {"enabled": false},
    "gdrive": {"enabled": false},
    "onedrive": {"enabled": false}
  }
}
```

401 with `auth:false` when unauthenticated.

### 3.2 `PUT /user`

Body is a partial user. Accepted keys:

| Key | Notes |
| --- | --- |
| `fullName` | 1–1000, cannot be empty |
| `name` | username change; unique, same regex |
| `email` | requires password confirmation via `password` or `oldpassword`; resets verification |
| `password` / `newpassword` + `oldpassword` | change password; revoke other sessions |
| `config` | deep-merge into config; unknown keys preserved; validate known enums |
| `groups` | replace whole groups array; validate IDs exist and are accessible roots; `_id` `g\d+` |
| `avatar` | URL string only for internal use; upload via `/user/avatar` |

Response: full `user` with `lastUpdate` advanced to the server's current time, even
when only `config` or `groups` changed. Errors: 400 `email required`,
`oldpassword incorrect`, or `config.<key>` for invalid config.

Groups are the only persistence of root ordering. Validate that each `collections[]`
ID is a root collection accessible to the user and appears in at most one group; do not
silently rewrite. The client sends the entire array after every group operation
(`app:src/data/sagas/collections/groups.js#L30-L35`).

### 3.3 `PUT /user/avatar` (POST alias)

Multipart field `avatar`. Max 10 MB, image MIME by sniff. Square-crop to 512×512,
store under `avatars/{user}/{hash}.webp`, update user. Response `{"result":true,"user":{…}}`.

### 3.4 `GET /user/stats`

```json
{
  "items": [
    {"_id": 0, "count": 1570},
    {"_id": -1, "count": 34},
    {"_id": -99, "count": 543}
  ],
  "meta": {
    "pro": true,
    "_id": 32,
    "changedBookmarksDate": "2026-01-01T00:00:00.000Z",
    "duplicates": {"count": 3},
    "broken": {"count": 31}
  },
  "result": true
}
```

`items` MUST include all three system collections in this order. Counts are active
items except `-99`. `meta.pro` is always true. `changedBookmarksDate` is the newest
`lastAction` for the user's accessible content.

### 3.5 `GET /user/subscription`

Free-Pro entitlement:

```json
{"result":true,"plan":"boond","status":"active","pro":true,"gateway":{},"links":{},"currentPeriodEnd":null,"cancelAtPeriodEnd":false}
```

The app stores and displays this; no endpoint gates on it. Never return 402.

IAP restore is a compatibility stub for unpatched Android/Safari builds:
`POST /user/subscription/google_restore` and `POST /user/subscription/apple_restore`
accept the receipt payload and return `{"result":true,"valid":false}` with HTTP 200.
This lets the client finish its flow without acknowledging a real purchase. Never call
Google/Apple receipt validation, never grant anything, and never return `valid:true`.
The patched client removes the IAP flow entirely.

### 3.6 2FA

- `GET /user/tfa` → `{"result":true,"secret":"BASE32","qrCode":"data:image/png;base64,…"}`.
  Generates a pending secret if none; does not enable yet.
- `POST /user/tfa {"code":"123456"}` → enables, returns
  `{"result":true,"user":{…},"recoveryCode":"abcd-efgh-…"}`. Store only hashes of the
  10 recovery codes; the plaintext is shown once.
- `DELETE /user/tfa {"code":"123456"}` → disables and clears secret/recovery codes.

### 3.7 Email confirmation

`POST /user/send_email_confirm` → `{"result":true}`; rate limit 3/hour per user.
Sends a signed token valid 24 hours.

### 3.8 `GET /user/remove`

Dangerous legacy GET. The web app links directly with no confirmation parameter
(`app:src/routes/settings/account/remove.js#L14`), so Boond MUST implement a
confirmation page rather than deleting on a bare GET. `POST /user/remove` is the
confirmation action:

- Without `confirm=1`, render a small HTML confirmation form (POST to the same path).
- With `confirm=1` (POST), schedule account deletion after 24 hours and immediately
  revoke sessions/tokens; or delete immediately with `?immediate=1` for admins.
- Return 303 to the app with a notice.

This is a deliberate safety divergence; document it in release notes. Never delete an
account via a cross-site GET.

### 3.9 Provider connections

`GET /user/connect/{provider}` where provider ∈ `google`, `apple`, `dropbox`, `gdrive`,
`onedrive`, `facebook`, `twitter`, `vkontakte`, `fcm_device`.

- OAuth providers: 307 to the provider consent URL with state; callback stores tokens
  in a secret table and sets `user.<provider>.enabled=true`.
- `GET /user/connect/{provider}/revoke`: revoke tokens, set enabled false, redirect to
  `BOOND_APP_URL/settings/account` or `/settings/backups`.
- Unconfigured providers: 501 `not_configured`.
- Accept a trailing slash (`/user/connect/{provider}/`) because the web app builds the
  URL with an empty suffix when connecting (`app:src/routes/settings/account/connect.js#L60`).
- On callback failure, redirect to the app settings page with
  `?connect_error=conflict|denied|failed`; the app reads this query to show a message.
- FCM is a POST endpoint, not a redirect: `POST /user/connect/fcm_device {"token":"…"}`
  upserts a device token for the user; return `{"result":true}`. Treat the token as
  secret; never echo it.

### 3.10 `GET /user/{name}`

Public profile by username or numeric ID:

```json
{"result":true,"user":{"_id":32,"name":"alice","fullName":"Alice","email_MD5":"…","avatar":"…","pro":true,"registered":"…"}}
```

Include only public fields. 404 `{result:false,error:-1,errorMessage:"not found"}`.
This route is documented as removed in the changelog but still present in the docs;
Boond implements it because public pages need it.

---

## 4. OAuth applications

Client object:

```json
{"_id":"5e1c382cf6f48c0211359083","name":"My App","description":"…","site":"https://…","icon":"https://…","redirects":["https://…/callback"],"secret":"…","created":"…"}
```

`secret` is returned only to the owner and only on create/reset (and in list/get for
owner compatibility; it is not a security boundary because the owner already controls
the app). Store an encrypted copy so the UI can display it; never log it.

### 4.1 `GET /oauth/clients`

`{"result":true,"items":[client…]}` for apps owned by the user, newest first.

### 4.2 `POST /oauth/client`

`{"name":"…","description":"…","site":"…","redirects":["https://…"]}`. Only `name`
required. Generates 24-hex `_id` and 32-byte `secret`. Validates URLs and redirect
URIs (absolute, https except localhost). Returns `{"result":true,"item":client}`.

### 4.3 `PUT /oauth/client/{id}`

Partial update of `name`, `description`, `site`, `redirects`, `icon`. Redirect URI
changes invalidate existing authorization codes but not access tokens. Return item.

### 4.4 `DELETE /oauth/client/{id}`

Delete the app, revoke all its tokens/codes, and remove it from users' connections.
Return `{"result":true}`.

### 4.5 `PUT /oauth/client/{id}/revoke`

Authorization depends on the caller:

- If the caller owns the client: revoke all access/refresh/test tokens for the app and
  remove all users' connections. This is the developer "revoke all tokens" action.
- Otherwise: revoke only the caller's own tokens for this app (the connections page's
  "disconnect"). Do not let a user revoke another user's connection.

Return `{"result":true}`. 404 if the client does not exist or the caller has no
connection and is not the owner.

### 4.6 `PUT /oauth/client/{id}/icon`

Multipart `icon`; 512×512; return item.

### 4.7 `PUT /oauth/client/{id}/reset_secret`

Rotate the client secret; revoke existing refresh tokens (access tokens may remain
until expiry). Return `{"result":true,"item":client}` with the new secret.

### 4.8 Test token

- `GET /oauth/client/{id}/test_token`: returns `{"result":true,"token":"rdtest_…"}`,
  creating one if absent.
- `POST /oauth/client/{id}/test_token`: creates or rotates, returns the new token.
- Test tokens never expire; revoking the app revokes them.

### 4.9 `GET /oauth/connections`

`{"result":true,"items":[client…]}` for apps the user has authorized. Include the
owner's name/icon/site but not the client secret. The app uses the presence of a
connection to show "connected" and calls `PUT /oauth/client/{id}/revoke` to disconnect.

### 4.10 `GET /oauth/authorize`

See [`auth-security.md`](auth-security.md#8-oauth2-authorization-server). Query parameters:
`client_id`, `redirect_uri`, optional `response_type=code`, `state`, `scope`,
`code_challenge`, `code_challenge_method`.

- Renders consent HTML (or JSON with `Accept: application/json` for tests).
- Approve → 303/307 to redirect with `code` and `state`.
- Deny → redirect with `error=access_denied`.
- Invalid client/redirect → HTML 400, never redirect.

### 4.11 `POST /oauth/access_token`

Form or JSON. See §5.6 of the main spec. Response:

```json
{"access_token":"rdt_…","refresh_token":"rdr_…","expires":1209599000,"expires_in":1209599,"token_type":"Bearer"}
```

For compatibility, `expires` is emitted as a Unix timestamp in **seconds** even though
the docs label it milliseconds; clients ignore it in favour of `expires_in`. Do not
compute deadlines from it.

---

## 5. Collections

### 5.1 `GET /collections`

Returns root collections accessible to the user. A root is a collection with no parent
that the user owns or has been invited to as a root share. Shared descendants are not
included here; use `/collections/all` or `/collections/childrens`.

```json
{"result":true,"items":[collection…]}
```

Each item has `access` computed for the current user and `count`.

### 5.2 `GET /collections/all`

Returns every accessible collection (roots, descendants, shared). The web app's startup
uses this instead of two calls (`app:src/data/sagas/collections/items.js#L47-L51`).
Result shape is the same as `/collections`. Do not include system collections.

### 5.3 `GET /collections/childrens`

Returns all accessible collections with a positive parent, regardless of depth. Sort
response by `parent.$id`, then `sort`, then `_id`. The client reconstructs the tree.

### 5.4 `GET /collection/{id}`

Returns one collection. 404 if inaccessible. `id` may be negative only for `-99`?
No: use `GET /collection/-99` only for delete semantics; reading system collections is
not supported. Return 404 for system IDs.

### 5.5 `POST /collection`

Body:

```json
{"title":"Development","view":"list","public":false,"parentId":null,"sort":100,"cover":[],"color":"#0c797d","description":""}
```

- Normalize `parent.$id`/`parentId`; support `"root"` as null.
- `sort`/`order`: if omitted, append (max sibling sort + 1). If provided, insert and
  renumber siblings.
- `slug`: generated from title, lowercased, ASCII, `-` separated, unique per user;
  maximum 80 chars. If empty, use `collection`. Once created, the slug is stable:
  changing the title does **not** regenerate it, so existing public links keep working.
  An explicit `slug` update is allowed only if the caller owns the collection and the
  new slug is unique; old links then 404 (documented).
- `cover`: accept string or array; normalize to zero/one-element array.
- `color`: validate `^#[0-9a-fA-F]{6}$`; default from title hash if absent (the UI has a
  deterministic color helper; the server may use any stable color).
- `public`: default false. Public requires verified email? Enforce at read time rather
  than creation; return 422 `email_unverified` when publishing without verification.
- Response full collection with `access` level 4.

### 5.6 `PUT /collection/{id}`

Partial update. Same fields plus `expanded`. Moving:

- `parentId`/`parent.$id`; `"root"`/null makes root.
- Reject self/descendant targets with 422 `collection_cycle`.
- Only the owner may move; members with write can edit title but not parent.
- Reordering uses `order`/`sort`; renumber siblings in the same parent.
- `public` changes update public page availability immediately and bump `lastAction`.
- `cover` array update does not delete the previous uploaded object until the new one
  is committed.

Response full collection.

### 5.7 `PUT /collection/{id}/cover`

Multipart `cover`; image max 20 MB; re-encode. Updates `cover` array and returns the
collection. Errors: `no file`, `file_invalid`, `file_size_limit`.

### 5.8 `DELETE /collection/{id}`

- Positive ID: move direct and descendant raindrops to Trash, delete descendants, then
  the collection. Owner only.
- `-99`: permanently delete all Trash items.
- Other system IDs: 400.
- Response `{"result":true}`.

### 5.9 `PUT /collections`

This single path has two body-dispatched behaviours:

1. `{"expanded":true|false}` — set expanded for all accessible collections.
2. `{"sort":"title"|"-title"|"-count"}` — reorder all root collections and groups.
3. `{"view":"list"|"simple"|"grid"|"masonry"}` — set all collection views and
   `user.config.default_collection_view` (app-specific extension).

If more than one key is present, apply them in the order expanded → sort → view. If
none, 400. Return `{"result":true}`.

### 5.10 `DELETE /collections`

Body `{"ids":[…]}`. Max 100. Delete each accessible owned collection and descendants;
move raindrops to Trash. Return `{"result":true,"modified":N}`. Inaccessible IDs are
ignored (do not leak existence). Empty `ids`: 400.

### 5.11 `PUT /collections/merge`

Body `{"to":<id>,"ids":[…]}`. The caller must own the destination and each
source. A writable share alone returns 403. For each source:
move all its raindrops (including descendants) into `to`, append tags/notes/highlights,
delete source collections and descendants, update counts. If `to` is one of `ids`,
ignore it as a source. Return `{"result":true,"modified":N}`.

Concurrent bookmark edits and deletes can return 409 when the stored record
has changed since the server read it. Reload the item before retrying.

### 5.12 `PUT /collections/clean`

Delete empty owned collections (no direct raindrops and no non-empty descendants), all
depths, excluding system IDs. Return `{"result":true,"count":N}`.

### 5.13 `GET /collection/{id}/lastAction`

```json
{"result":true,"lastAction":"2026-01-01T00:00:00.000Z:42","version":"9f2c1a"}
```

`id=0` for global. See SPEC §8.13. Always 200 for an accessible user, even if no
changes yet (use user creation time / initial version).

### 5.14 Covers

- `GET /collections/covers` → featured icons. Boond returns its Icons8 Flat Color
  defaults with absolute `png` URLs.
- `GET /collections/covers/{text}` → search the local icon packs by title/tag,
  including Icons8, Boxicons, Material Icons, Font Awesome, Feather, Ionicons,
  Bootstrap Icons, Remix Icon, Heroicons, and css.gg subsets. The web app calls
  `collections/covers/<encoded>`; an empty search produces a trailing slash
  (`app:src/data/sagas/covers.js#L19`), so register both `/collections/covers` and
  `/collections/covers/` and treat the empty text as "featured".
- Font-pack icons carry `pack`/`glyph`; SVG-pack icons carry an absolute `png` URL
  pointing at the anonymous, immutable `/v1/icons/cover/{pack}/{key}` asset endpoint.
- Both are anonymous and cacheable.

---

## 6. Sharing

### 6.1 `GET /collection/{id}/sharing`

Owner or collaborator may read. Response:

```json
{"result":true,"items":[
  {"_id":373381,"email":"some@mail.com","email_MD5":"…","fullName":"Jakie","registered":"…","role":"viewer"}
]}
```

- For a viewer caller, omit other collaborators' emails (`email:""`) per docs.
- Include pending email invitations with `pending:true` and `role`; the app may ignore
  extra fields.
- System collections: 400.

### 6.2 `POST /collection/{id}/sharing`

Owner only. Body:

```json
{"role":"member","emails":["a@example.com"],"link":true}
```

- `role` ∈ `member`, `viewer`.
- If `emails` present: max 10; create per-email invitations and send emails. Return
  `{"result":true,"emails":["a@example.com"]}` (documented shape).
- If `emails` absent/empty: create a reusable invite link with the role, return
  `{"result":true,"link":"https://app.example.com/join/<token>","role":"member"}`.
  The app uses this shape (`app:src/data/sagas/collections/sharing.js#L50-L66`).
- A collection may have at most one active reusable link per role; rotation is allowed
  via `POST` with `{"rotate":true}` (extension).
- Max 100 pending invitations per collection; 403 `too_many_invites`.
- Only the owner can invite; members cannot re-share (product docs).

### 6.3 `DELETE /collection/{id}/sharing`

- Owner: remove all collaborators and revoke invitations/links (unshare).
- Collaborator: leave the collection (remove own share), do not affect others.
- Return `{"result":true}`.

### 6.4 `PUT /collection/{id}/sharing/{userId}`

Owner only. `{"role":"member"|"viewer"}`. Cannot change own role; cannot remove the
last owner (there is one owner). Return `{"result":true}`.

### 6.5 `DELETE /collection/{id}/sharing/{userId}`

Owner only. Remove collaborator and revoke their access immediately. Return
`{"result":true}`.

### 6.6 Accept invite

- `GET /collaborators/join?token=…` (web client path): authenticated user accepts the
  invite. Response `{"result":true,"cId":<collectionId>}`. Errors 403 with
  `CollaboratorsIncorrectToken`, `CollaboratorsNoCollection`, `CollaboratorsAlready`.
- `POST /collection/{id}/join {"token":"…"}` (documented path): response
  `{"result":true,"role":"member"}`.
- A reusable link may be accepted by many users until rotated/revoked. A per-email
  invitation is single-use and bound to the email (if the authenticated user's email
  differs, 403).
- After joining, add the root collection (or the shared parent) to the user's default
  group if not already present; update `lastAction`.

### 6.7 Access changes

On any sharing change:
- bump `lastAction` for the collection and all descendants;
- invalidate the affected users' collection caches by bumping their global token;
- update `access` in responses (`level`, `draggable`, `for`, `root`);
- add/remove the collection from the collaborator's groups (root share) without
  deleting their own ordering of other collections;
- do not copy raindrops.

---

## 7. Raindrops

### 7.1 `GET /raindrops/{collectionId}`

Query: `search`, `sort`, `page`, `perpage`, `nested`, optional `ids`.

- `ids` comma-separated or repeated: restrict to those IDs (still applies access and
  collection scope). The export UI uses `ids` for selection.
- `title:`, `excerpt:`, `note:` and `link:` match case-insensitive substrings.
  Percent signs, underscores and backslashes are literal characters.
- Quote multiword search values as in `#"two words"` or `title:"hello world"`.
  Prefix the filter with `-` to exclude matches.
- `created:` and `lastUpdate:` search filters use UTC calendar days, months or years.
  Midnight on March 1 matches `created:>2024-02` and falls outside `created:<=2024-02`.
- Response `{result:true,items:[…],count:N}`.
- Include `collection`, `collectionId`, `user`, `creatorRef`, `tags`, `media`,
  `highlights`, `reminder`, `cache`, `file` as applicable.
- For public/anonymous requests, include only public items and strip private fields.

### 7.2 `GET /raindrop/{id}`

Query `html` (presence or `1`): include sanitized reader HTML in `item.html`.
Response `{result:true,item:{…}}`. 404 if inaccessible.

### 7.3 `POST /raindrop`

Body fields:

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `link` | string | yes | absolute http/https |
| `collectionId` / `collection.$id` | number | no | default `-1` |
| `title` | string | no | ≤1000 |
| `excerpt` | string | no | ≤10000 |
| `note` | string | no | ≤10000 |
| `type` | string | no | enum (`link`, `article`, `image`, `video`, `document`, `audio`, `book`); inferred if absent. `book` is a Boond superset for EPUB uploads; docs list six values |
| `tags` | string[] | no | ≤100 tags, each ≤100 |
| `media` | object[] | no | `{link,type?,width?,height?,screenshot?}` |
| `cover` | string | no | URL or `<screenshot>` |
| `important` | bool | no | default false |
| `created` | timestamp | no | imports only |
| `lastUpdate` | timestamp | no | ignored unless admin |
| `order` | number | no | insert position |
| `highlights` | object[] | no | created with item |
| `reminder` | object | no | `{date}` |
| `pleaseParse` | object | no | enqueue parse if present |
| `file` | object | no | internal upload path only |

Response full item. 400 on invalid URL/collection/limits; 404 for inaccessible
collection.

### 7.4 `POST /raindrops`

`{"items":[…]}`. Max 1000. Atomic. The JSON body limit MUST be at least 32 MiB so a
1000-item batch at maximum field sizes fits; response `{"result":true,"items":[…]}` preserving
input order. Each item is created as in §7.3. For performance, validate all items
first, then insert in one transaction. Empty array: 400.

### 7.5 `PUT /raindrop/{id}`

Partial update. Accepted fields are the create fields plus:

- `removed` (bool): set false only when restoring.
- `collection` `{$id}` and `collectionId`.
- `order`.
- `pleaseParse`.
- `highlights`.
- `cover` and `media`; `cover:"<screenshot>"` queues a screenshot.
- `tags`: replace the full set for single update.
- `reminder`: set/clear.

`media` and `cover` replace the existing values on a single-item update; send `media:[]`
or `cover:""` to clear. Batch update appends them instead. Response full item. 404 if
inaccessible/permanently deleted. Moving to a collection requires write access to both
source and target.

### 7.6 `PUT /raindrops/{collectionId}`

Batch update. Query: `search`, `nested`, `dangerAll=true`. Body: `ids` (array) and any
of `important`, `tags`, `media`, `cover`, `collection` `{$id}`, `order`.

- Selector: `ids` if present; otherwise `dangerAll=true` selects every item in the
  current scope. The app sends this for "select all" with no `ids` and no search
  (`app:src/data/sagas/bookmarks/selectMode.js#L202-L231`), so Boond MUST accept it.
  `dangerAll=true` is the explicit confirmation flag; never treat a missing selector
  as "all" without it.
- `tags` appends (deduplicates); `tags:[]` clears.
- `media` appends; `media:[]` clears.
- `cover` sets; `<screenshot>` queues per item.
- Returns `{result:true,"modified":N}` (the docs leave the shape blank; superset).
- `collectionId=0` is supported by the app's select-all flow; it means all active
  accessible items. The docs claim it is unsupported; Boond supports it because the
  client depends on it. `-99` batch update is supported for restore; `-1` for unsorted.

### 7.7 `DELETE /raindrop/{id}`

Trash or permanent delete per SPEC §8.3. Response `{"result":true}`. Not idempotent in
the destructive direction; clients must not blindly retry a DELETE after a timeout.
Servers MAY detect an exact retry via `Idempotency-Key` (not used by clients) and
return the previous result; otherwise document the risk.

### 7.8 `DELETE /raindrops/{collectionId}`

Query: `search`, `nested`, `dangerAll`. Body `{"ids":[…]}`. Same selector rules as
batch update. `collectionId=-99` permanently deletes. Response
`{"result":true,"modified":N}`.

### 7.9 `PUT /raindrop/file`

Multipart fields: `file` (required), `collectionId` (string/number, optional).
See SPEC §8.11. Response full item. Errors exactly:

```json
{"result":false,"error":-1,"errorMessage":"no file"}
{"result":false,"error":"file_invalid","errorMessage":"File is invalid"}
{"result":false,"error":"file_size_limit","errorMessage":"File size limit"}
```

### 7.10 `PUT /raindrop/{id}/cover`

Multipart `cover`. Updates `cover` string and prepends media. Response full item.
Errors same as upload (without `no file` integer? use `-1` for no file).

### 7.11 Media and archive endpoints

- `GET /raindrop/{id}/file?download` → file bytes; `Content-Type` from metadata;
  `Content-Disposition: attachment` when `download` is present. Auth or public access.
- `GET /raindrop/{id}/cache`:
  - `?json=1` → `{"result":true,"link":"https://…"}`.
  - `?download` → attachment.
  - otherwise 307 to signed URL if ready; 404 `cache_not_ready` if not.
  - Only the owner/collaborator may access; public pages never expose archives.
- `GET /raindrop/{id}/highlights.txt` and `.csv` → attachment.
- `GET /raindrop/preview/{id}` → HTML reader. Auth optional for public items.
- `GET /raindrop/{id}/suggest` and `POST /raindrop/suggest` → non-AI suggestions.

### 7.12 Global highlights

- `GET /highlights?page=0&perpage=25`: all highlights of the current user across
  raindrops, newest first. Response:

```json
{"result":true,"items":[
  {"_id":"62388e9e48b63606f41e44a6","note":"…","color":"red","text":"…","created":"…","lastUpdate":"…","tags":["tag"],"raindropRef":123,"link":"https://…","title":"…"}
]}
```

- `GET /highlights/{collectionId}?page=&perpage=`: scoped to a collection (and
  descendants when `nested=true`); public collections allow anonymous read.
- `perpage` default 25, max 50. `count` is not required by the client but MAY be
  included.
- Only highlights on accessible raindrops; no Trash.

### 7.13 `GET /raindrops/links`

Plain text, one line per active accessible raindrop:
`<id></-rl-/><percent-encoded-link>`. Content-Type `text/plain; charset=utf-8`.
Stream the complete list (no truncation; 413 if an operator cap is exceeded), send
`ETag` and honor `If-None-Match`, include files and articles. Used by the extension's
badge, which cannot page.

### 7.14 Recent searches

- `GET /raindrops/recent/search` → `{"result":true,"items":[{"_id":"query","collectionRef":0}]}`.
- `DELETE /raindrops/recent/search` → `{"result":true,"modified":N}`. `modified` MUST be
  greater than zero when rows were deleted; the client treats zero as an error
  (`app:src/data/sagas/bookmarks/recent.js#L62-L66`). If there are no rows, return
  `{"result":true,"modified":0}` (the client may show an error, but there is nothing to
  clear; document it).
- Record a search only for authenticated list requests with a non-empty `search`,
  debounced to one write per query per 10 seconds; max 20 per user.

### 7.15 Deprecated filter alias

`GET /raindrops/{collectionId}/filters` → same handler as `/filters/{collectionId}`.
Kept for old clients; no new features.

---

## 8. Tags

### 8.1 `GET /tags` / `GET /tags/{collectionId}`

`collectionId` optional (default `0`), can be `-1`, `-99`, or a positive ID with
`nested=true`. Response:

```json
{"result":true,"items":[{"_id":"api","count":100}]}
```

Counts exclude Trash. Sort by count desc then name, unless `tagsSort=_id` (name asc).
Accept and ignore `perpage`/`page` (the client may reuse the list helper); tags are not
paginated.

### 8.2 `PUT /tags/{collectionId}`

Supports rename and merge:

```json
{"tags":["old"],"replace":"new"}
{"tags":["a","b"],"replace":"new"}
{"tag":"old","replace":"new"}
```

- If `tags` has one item → rename; more → merge.
- `replace` required, non-empty; trim/collapse.
- `collectionId=0` all; positive restricts to that collection and descendants.
- Returns `{"result":true}`; 400 if `replace` empty or `tags` missing.

### 8.3 `DELETE /tags/{collectionId}`

Body `{"tags":["a","b"]}`. Removes tags from matching items; returns `{"result":true}`.
`DELETE /tag?tag=name` is a legacy alias.

### 8.4 `GET /tags/recent`

`{"result":true,"items":[{"_id":"tag","count":3}]}`, max 20, most recently used first.
Update `lastUsedAt` whenever a tag is added to a raindrop.

---

## 9. Filters

### 9.1 `GET /filters/{collectionId}`

Query: `tagsSort=-count|_id`, `search`, `nested`.

Response (flat, not an envelope):

```json
{
  "result": true,
  "tags": [{"_id":"api","count":100}],
  "types": [{"_id":"article","count":313},{"_id":"image","count":143}],
  "created": [{"_id":"2025-01","count":12}],
  "lang": [{"_id":"en","count":300}],
  "important": {"count":59},
  "notag": {"count":1366},
  "broken": {"count":31},
  "duplicate": {"count":7},
  "duplicates": {"count":7},
  "note": {"count":12},
  "highlights": {"count":8},
  "reminder": {"count":3}
}
```

- Always include `result:true`, `tags`, `types`, `important`, `notag`, `broken`,
  `duplicate`, `duplicates`.
- `created` last 24 months present; `lang` only when detected.
- Counts respect `search` and scope; Trash excluded unless `collectionId=-99`.
- `types` includes `link` if present, despite the docs' example omitting it.
- `perpage` is accepted and ignored on this endpoint (the web client reuses its list
  query helper, so it may send `perpage=40`); filters are aggregate, not paginated.

---

## 10. Import

### 10.1 `GET /import/url/parse`

Query `url`. Response as SPEC §8.9. Always HTTP 200 with `result:true`, even on
failure, including `error` and `errorMessage`. This is the only endpoint where
`result:true` coexists with `error`.

The page is fetched through the SSRF-safe fetcher (public hosts only, 512 KiB, 8 s)
and parsed for OpenGraph/Twitter tags, plain `description`, JSON-LD, and
`<link rel=canonical>`. The title has a leading `"<site> - "` and a trailing
`" · <site>"` removed; the description loses a trailing `" - <x>"` when `<x>` also
appears in the title (GitHub appends `- owner/repo`). `type` comes from `og:type` or
the JSON-LD `@type` and falls back to `link`.

When the page cannot be read (offline, bot wall, non-HTML), the endpoint still
returns the same shape with a title derived from the URL path and an empty
`excerpt`, so callers always have something usable.

The same parser runs in the background for `pleaseParse` on create and update. It
only fills fields that are still empty, so a title, description, cover, media or
type supplied by the client or the user is never overwritten, and it bumps
`last_action` only when something actually changed.

Examples:

```json
{"item":{"title":"Example","excerpt":"…","media":[{"type":"image","link":"…"}],"type":"article","parser":"local","meta":{"possibleArticle":true,"canonical":"https://example.com/","tags":[]}},"result":true}
```

```json
{"error":"not_found","errorMessage":"url_status_404","item":{"title":"https://example.com/x","excerpt":"","media":[],"type":"link","parser":"local","meta":{"possibleArticle":false,"canonical":"https://example.com/x","tags":[]}},"result":true}
```

### 10.2 `GET/POST /import/url/exists`

GET query `url` (single); POST JSON `{"urls":[…]}` (max 1000).

Response:

```json
{"result":true,"ids":[3322,12323],"duplicates":[{"link":"https://example.com/x","_id":3322}]}
```

Return `result:true` with empty arrays when none; clients also accept `result:false`.

### 10.3 `GET /import/url/iframeable`

Query `url`; HEAD/GET with short timeout; return `{"result":true}` or
`{"result":false}`. Cache 1 hour. Never fetch private hosts.

### 10.4 `PUT /import/file` (POST alias)

Multipart `import`. See SPEC §8.9 and [`import-export.md`](import-export.md).
Response is a folder tree plus `count`:

```json
{
  "result": true,
  "items": [
    {"title":"Web","folders":[{"title":"Default","folders":[],"bookmarks":[{"link":"https://…","title":"Name","lastUpdate":"…","tags":["tag"],"excerpt":""}]}],"bookmarks":[]}
  ],
  "count": {"bookmarks":1,"folders":1,"tags":1,"duplicates":0,"highlights":0}
}
```

The preview also returns a random 32-hex `importId`. The upload limit is
the smaller of `BOOND_MAX_UPLOAD_BYTES` and 64 MiB. ZIP members must fit
64 MiB expanded. At most 100,000 bookmarks and 100,000 folders are accepted.
Invalid files receive 422 and oversized uploads receive 413.

### 10.5 `PUT /import/commit`

Requires a browser session. Send multipart fields `import` (the same original
file), `importId` (from the preview) and `mode`. The response includes
`result: true` and the import ID. A retry with the same account, ID, mode and
file returns success without writing twice. Reusing the ID with different
content or mode fails validation. Deploy the updated server before clients.

- `new` skips existing live URLs and reuses only owned private folders at the
  same parent and title. Published folders, shares and active invites are excluded.
- `all` creates new private collections and keeps duplicate URLs.
- `from_scratch` moves existing live bookmarks to Trash and replaces owned
  collections in the same transaction as the import. A failure rolls it back.

Backup imports distinguish the synthetic Unsorted folder from a folder with
that name. Trash entries retain their deleted state and are linked to the
new collection IDs, with Unsorted as the fallback for missing parents.
File contents require a separate media backup.

---

## 11. Export and backups

Personal S3 settings come from `GET /user/backup_destination`. A successful
response includes `destination.configured` even for first-time setup.
`POST /user/backup_destination/test` tests the persisted destination. Save
edits with a successful PUT before testing them.

### 11.1 `GET /raindrops/{collectionId}/export.{format}`

- `format`: `html`, `csv`, `txt`, `zip`.
- Query: `search`, `sort`, `ids` (comma-separated), `perpage` (accepted/ignored).
- Auth: owner/collaborator/public read.
- Content types:
  - `html`: `text/html; charset=utf-8`
  - `csv`: `text/csv; charset=utf-8`
  - `txt`: `text/plain; charset=utf-8`
  - `zip`: `application/zip`
- `Content-Disposition: attachment; filename="raindrops-<id>-<YYYYMMDD>.<ext>"`.
- 413 if the generated archive exceeds the configured export cap.
- See [`import-export.md`](import-export.md) for column/folder formats.

### 11.2 `GET /backups`

```json
{"result":true,"items":[{"_id":"659d42a35ffbb2eb5ae1cb86","created":"2024-01-09T12:57:07.630Z","status":"ready","format":["html","csv"],"size":123456}]}
```

Newest first. Read `status`, `error`, `destination` and `remoteError` separately.
`remoteUnknown` flags an older remote copy whose location cannot be verified.
`deletePending` indicates cleanup is in progress or awaiting retry.

### 11.3 `POST /backup`

Enqueues a backup for the current user. The default response is plain text.

```
Backup accepted. Check its status in Settings → Backups.
```

For automation send `Accept: application/json` to receive
`{"result":true,"jobId":"…","status":"queued"}`. The GET alias requires a
JSON request. The limit is two requests per user per hour. A recent queued
or ready job may be returned. Failed jobs are eligible for retry.

### 11.4 `GET /backup/{id}.{format}`

`format` ∈ `html`, `csv`, `zip`. Owner only. Stream the stored
artifact with `Content-Disposition: attachment`. 404 if unknown/expired/not owned.
`id` is a 24-hex string; reject path traversal and overly long IDs.

### 11.5 Per-user S3 destination

Session-cookie routes (not bearer-token routes, because credentials are involved):

| Method | Path | Purpose |
| --- | --- | --- |
| GET | `/v1/user/backup_destination` | Read the account's S3 settings; never returns the secret |
| PUT | `/v1/user/backup_destination` | Save endpoint, region, bucket, prefix, access key, optional secret, path-style, SSE, enabled |
| DELETE | `/v1/user/backup_destination` | Remove the personal destination |
| POST | `/v1/user/backup_destination/test` | Write/delete a small object to verify permissions |
| POST | `/v1/backup/{id}/s3` | Re-upload a ready backup to the current destination |
| DELETE | `/v1/backup/{id}/s3` | Delete the remote copy only |

The secret is write-only. Omitting `secretKey` on update preserves the stored value.
Endpoints must be HTTPS unless `BOOND_USER_S3_ALLOW_PRIVATE=true`; user endpoints
outside that opt-in may not resolve to private, loopback, or link-local addresses.
Backups include `destination` (`local`, `operator`, `user`) and `remoteError` when a
remote upload failed.

---

## 12. Service endpoints

### 12.1 Health

- `GET /healthz` → 200 `{"status":"ok"}`; no dependencies checked.
- `GET /readyz` → 200 only when PostgreSQL, migrations, and storage are ready; else 503
  with a list of failing checks.
- `GET /version` → `{"name":"boond","version":"…","commit":"…","go":"…"}`.

### 12.2 Favicon and render

- `GET /favicon/{domain}`: fetch `<domain>/favicon.ico`, then parse HTML for
  `<link rel=icon>`, cache bytes for 7 days, return PNG/ICO with long cache. Reject
  non-http(s), private hosts, >1 MB.
- `GET /render/{encodedURL}` or `GET /render?url=…`: optional thumbnail. Return a generated PNG/WebP for a URL
  if a browser/renderer is configured; otherwise 501 `render_not_configured`. Cache by
  URL hash. This replaces `https://rdl.ink/render/...` for the patched clients.
- Both are anonymous but rate-limited by IP; no cookies.

### 12.3 AI/MCP rejection

Every path under `/v1/ai`, `/rest/v1/ai`, `/v2/ai`, `/rest/v2/ai`, and
`/rest/v2/ai/mcp` returns:

```json
{"result":false,"error":"not_implemented","errorMessage":"AI features are not part of Boond"}
```

HTTP 501. No outbound calls, no data collection.

---

## 14. Admin console

The admin console is bundled at `/admin` and uses the normal session cookie with
`users.is_admin = true`. It is not part of the public Raindrop API contract.

| Method | Path | Purpose |
| --- | --- | --- |
| GET | `/admin` | Admin HTML (login page when unauthenticated/non-admin) |
| POST | `/admin/login` | Admin form login |
| GET | `/admin/api/users` | List users |
| POST | `/admin/api/users` | Create user |
| PUT | `/admin/api/users/{id}` | Edit user/password/admin flag |
| DELETE | `/admin/api/users/{id}` | Soft-delete user |
| GET/PUT | `/admin/api/settings` | Read/save persisted env overrides |
| GET | `/admin/api/backups` | List backups, per-user coverage, totals |\n| POST | `/admin/api/backups` | Queue a backup for `userId`, `userIds`, or all users |\n| DELETE | `/admin/api/backups` | Batch-delete archives by `ids` |
| GET | `/admin/api/backups/{id}/download` | Download ZIP |
| DELETE | `/admin/api/backups/{id}` | Delete local/S3 backup |
| GET | `/admin/api/dump` | Stream a `pg_dump` SQL archive |

Non-admin sessions are redirected to `/admin/login`; admin APIs return 401.

---

## 13. Status code matrix for client CRUD

| Operation | 200 | 400 | 401 | 403 | 404 | 409 | 413 | 422 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| List raindrops | yes | bad query | no auth | — | no collection | — | — | — |
| Get raindrop | yes | — | no auth (private) | — | unknown/inaccessible | — | — | — |
| Create raindrop | yes | invalid URL/fields | no auth | no write access | collection missing | — | payload too big | — |
| Update raindrop | yes | invalid fields | no auth | no write | unknown/inaccessible | — | — | cycle/reminder invalid |
| Delete raindrop | yes | — | no auth | no write | unknown | — | — | — |
| Create collection | yes | invalid view/title | no auth | — | parent missing | duplicate slug (retry auto) | — | parent cycle |
| Update collection | yes | invalid | no auth | no write/owner | unknown | — | — | cycle |
| Delete collection | yes | system id | no auth | not owner | unknown | — | — | — |
| Share | yes | no emails/invalid role | no auth | not owner/limit | collection missing | already shared | — | — |
| Upload | yes | no file/invalid | no auth | no write | collection missing | — | size | — |
| Export | yes | bad format | no auth | no read | unknown | — | too big | — |


- **Admin panel**: user table now shows 2FA state and active session count, with
  "Reset 2FA" and "Sign out" (revoke every session and OAuth token) actions. Both
  are audited and the affected user is emailed.
