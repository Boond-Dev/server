# Agent instructions for Boond

## Release and versioning workflow

This repository ships **both** a server image and a web image from the same commit.
Follow this every time, without being asked:

1. **Version**
   - The latest built release is **v0.16.21** (server and web).
   - The next build must be **v0.16.22**, then **v0.16.23**, **v0.16.24**, ...
   - Every commit advances `VERSION` by one patch within the current series, so each
     commit names the version it ships as.
   - Never reuse a version tag. Never silently fall back to `latest` only.
   - If the user asks for a new feature release, still increment the patch unless
     they explicitly ask for a minor/major bump.

2. **Test before building**
   - `go test ./...`
   - relevant integration tests (`go test -tags=integration ./internal/httpapi -run ...`)
   - build the web bundle when web overrides changed.
   - extension overrides changed: `node extension/scripts/lint-overrides.cjs` **and**
     rebuild/repackage both extension bundles. The lint catches imports dropped from
     an override while still used, which crashes the popup silently (blank popup, no
     visible error). Release the extension version from `extension/version.json`
     (`6.8.6-b0.NN`); bump it whenever bundle contents change.

3. **Build both images with the same version**
   - Server: `.github/workflows/build-push.yml`
   - Web: `.github/workflows/build-web.yml`
   - Dispatch both with `tags=vX.Y.Z,latest`, using the next version (currently `v0.16.22`).
   - Both workflows resolve tags themselves: they always publish `v<VERSION>` and
     `latest`, whatever the input says, and fail a tag push whose ref disagrees with
     the `VERSION` file. Extra tags in the input are kept, never substituted.
   - Wait for both workflow runs to finish successfully.
   - Verify both the version tag and `latest` manifests were pushed, and that the two
     digests match for the same commit. `latest` silently drifting is what broke
     v0.16.18-v0.16.20 (only the web image had been dispatched with both tags).

4. **Record the release**
   - Load the `boond-release-notes` skill before writing or editing GitHub release notes.
   - Commit the source changes before dispatching.
   - Keep release notes in the final response: version, both workflow run URLs,
     image names, and deployment command.

See [docs/releases.md](docs/releases.md) for the exact commands.

## How agents work here

Boond is a self-hosted, Raindrop-compatible server (`internal/`) plus a web bundle
(`web/`) and browser extensions (`extension/`) generated from the same upstream client.
A fix is only real when it works on all three, so the full stack is in scope by default.

### The loop

1. **Triage.** Classify the request in one line before touching code (see the branch
   table below). *Done when:* the work type and the affected layer(s) are named.
2. **Ground truth.** Reproduce the behaviour and capture real values: the HTTP
   response, the database row, the extracted metadata, the payload the client sends.
   Trace one value end to end — client saga → HTTP handler → store query — before
   forming a theory. *Done when:* you hold the exact observed value and the exact code
   that produces it. If reproduction is impossible (needs live network, paid account,
   user's machine), say so and state what you verified instead.
3. **Locate the layer.** The same symptom can come from the extension bundle, the web
   bundle, the JSON contract, or the database. Prove which one owns the bug.
   *Done when:* you can name the file and function that produces the wrong value, and
   why the other layers are innocent.
4. **Fix at the root.** Smallest change that makes the contract correct. Reuse the
   existing seams instead of adding new ones: `archive.Fetch` for outbound HTTP,
   `requireUser`, `s.audit`, `writeJSON`, `platform.NormalizeURL`. Migrations are
   forward-only files in `internal/store/migrations`, applied in lexical order.
5. **Prove it.** `go test ./...`, targeted `go test -tags=integration`, and — for a bug
   — a test that fails before the change and passes after. Keep the client contracts
   green: `TestCSRFNativeClients`, `TestCSRFNativeLegacyOptOut`, `TestExtensionCSRF`,
   `TestCORSMatrix`, and `node extension/scripts/lint-overrides.cjs`. *Done when:* you
   can quote the command output rather than summarise it.
6. **Ship.** Bump `VERSION`, commit, then follow *Release and versioning workflow*
   below: both images, both tags, notes from the `boond-release-notes` skill.

### Where each work type starts

| Work type | Start at | Extra requirement |
|---|---|---|
| Bug or regression | 2 | A test that fails first; name the layer from step 3 in the report |
| Feature or audit item | 1 | Update the contract docs the clients read (`docs/api-reference.md`) |
| Dependency PR | 5 | Verify locally and wait for pull request tests before merging |
| Release only | 6 | Confirm `latest` and `v<VERSION>` share a digest before calling it done |
| Investigation | 2 | Report findings; commit only when asked |

### Working agreements

- **Evidence over claims.** Quote the command, the response body, the image label, the
  digest. A green workflow is not evidence the right artifact exists — check the
  artifact. `server:latest` silently pointing at a three-release-old commit is the
  cautionary tale behind this rule.
- **One logical change per commit**, and every commit advances `VERSION`. The tag and
  the tree must always agree.
- **Answer the question that was asked.** When reporting, separate *changed*,
  *verified*, and *still unproven* — and never present an unverified claim as a fact.
- **Ask before building the wrong thing.** Ambiguous requirements get one question,
  not a rewrite.
- **State the blast radius** of a change when it touches the API contract, migrations,
  or anything a released client depends on.

### Known traps

- Edit markdown and Go files with targeted edits. A whole-file rewrite through a shell
  string replace silently drops backticks and `\n` escapes.
- `pwsh` has no `grep` and no heredocs: use `Select-String`, and write commit messages
  to a file for `git commit -F`. Scratch files go in `.gotmp/` (gitignored).
- Prefer authoritative sources over rendered pages: package facts from the
  distribution's `APKINDEX`, image contents from the registry API, API shapes from the
  client bundle that consumes them.
- The extension ships only when `extension/version.json` is bumped and both bundles are
  rebuilt; a server-only change needs no extension release.

### Reference

- Release commands and tag resolution: `docs/releases.md`
- Test layout and expectations: `docs/testing.md`
- API contracts the clients depend on: `docs/api-reference.md`
- Architecture and seams: `docs/architecture.md`

## Agent skills

### Issue tracker

Issues live in GitHub Issues on `Boond-Dev/server`, managed with the `gh` CLI. See `docs/agents/issue-tracker.md`.

### Triage labels

Default five-role vocabulary: `needs-triage`, `needs-info`, `ready-for-agent`, `ready-for-human`, `wontfix`. See `docs/agents/triage-labels.md`.

### Domain docs

Single-context: one `GLOSSARY.md` and `docs/adr/` at the repo root. See `docs/agents/domain.md`.
