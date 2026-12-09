# Releases

Boond releases both the Go server and the bundled web client from the same commit.

## Version policy

- Latest built release: **v0.16.18** (server and web).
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
  -f tags=v0.16.19,latest
gh workflow run build-web.yml \
  --repo Boond-Dev/server \
  --ref main \
  -f tags=v0.16.19,latest

# 5. Wait for both runs, then confirm the manifests
gh run list --repo Boond-Dev/server --limit 4
```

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













