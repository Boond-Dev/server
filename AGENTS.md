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















