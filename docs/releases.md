# Releases

Boond releases both the Go server and the bundled web client from the same commit.

## Version policy

- Latest built release: **v0.16.21** (server and web).
- Every subsequent build increments the patch: **v0.16.1**, **v0.16.2**, ...
- Both images use the same version and both are also tagged `latest`.
- Never reuse a version tag.

## Commands

```sh
# 1. Verify
go test ./...
go test -tags=integration ./internal/httpapi -run TestIntegrationHTTPExportBackup

# 2. Build the web bundle if web overrides changed
cd .webbuild
npm run build
# copy the result into web/build, preserving web/build/config.js

# 3. Commit before dispatching
git add -A
git commit -m "..."
git push origin main

# 4. Dispatch both images with the same tag
gh workflow run build-push.yml \
  --repo Boond-Dev/server \
  --ref main \
  -f tags=v0.16.22,latest
gh workflow run build-web.yml \
  --repo Boond-Dev/server \
  --ref main \
  -f tags=v0.16.22,latest

# 5. Wait for both runs, then confirm the manifests
gh run list --repo Boond-Dev/server --limit 4
```

## Tag resolution

Both workflows resolve the tags themselves, so a caller cannot publish a version
tag without `latest` or the other way round:

- the version tag comes from the `VERSION` file (`v<VERSION>`), not from the input;
- `latest` is always added;
- extra tags from the `tags` input are kept (`edge`, for example), never substituted;
- a tag push whose ref disagrees with `VERSION` fails before building, so a release
  can never publish a tag that names different code;
- the build/push step runs twice when a registry error interrupts the first attempt
  (`failed to fetch oauth token: unavailable` happens after the layers upload, so the
  retry hits the cache), and a verification step confirms every promised tag is
  readable from the registry.

This exists because tag pushes used to publish only `vX.Y.Z`, which left
`server:latest` on an old commit while the web image was up to date.

## Images

- `ghcr.io/boond-dev/server:v0.16.0`
- `ghcr.io/boond-dev/server:latest`
- `ghcr.io/boond-dev/web:v0.16.0`
- `ghcr.io/boond-dev/web:latest`

## Checklist

- [ ] Tests pass.
- [ ] Web bundle contains the latest overrides.
- [ ] Server and web were built from the same commit.
- [ ] Both version tags and both `latest` tags were pushed.
- [ ] The release summary names both workflow runs.













