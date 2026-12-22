# Boond browser extensions

Firefox is published on addons.mozilla.org:
[**Boond for Firefox**](https://addons.mozilla.org/addon/boond/).

Boond has no paid features. The extension ships no Pro/payment UI.

Prebuilt Chrome and Firefox extensions, based on the MIT-licensed Raindrop.io
client. The UI is unchanged except for the server-connection layer. See
[`LICENSE`](LICENSE) for the MIT notice.

## Versioning

Boond extensions use `vUpstream-bOurversion`:

```text
6.8.6-b0.21
```

`6.8.6` is the Boond extension version derived from the upstream client;
`b0.21` is the Boond release suffix. The source of truth is
[`version.json`](version.json). Browser manifests require numeric versions, so
the manifest uses `6.8.6.21`. Chrome exposes `6.8.6-b0.21` as `version_name`.
Firefox/AMO does not display a separate `version_name`, so its manifest version is
numeric, but the repository and release artifacts use `6.8.6-b0.21`.

## How it works

On first install the extension opens a setup page asking for your Boond server URL.
After you enter it:

1. The extension requests host access to that origin.
2. The extension verifies the Boond API before saving the URL to extension storage and `localStorage`.
3. The extension opens the normal login screen.
4. Every API request uses `<server>/v1/`.

The value is stored locally in the extension; no server URL is baked into the image.
Change the connection later in the extension's server settings.

The `tabs` permission is included in the manifest so the toolbar icon can show the
blue saved-page checkmark immediately. On an older build where it was optional, use
**Enable saved page indicator** on the welcome page or grant the permission from the
browser’s extension settings.

## Install unpacked

- Chrome/Edge: `chrome://extensions` → Developer mode → Load unpacked → `extension/chrome`
- Firefox: `about:debugging#/runtime/this-firefox` → Load Temporary Add-on → `extension/firefox/manifest.json`

Publish the contents of `extension/chrome` or `extension/firefox` as the store ZIP.
The Chrome build is distributed from GitHub releases rather than the Chrome Web Store.
Do not zip only the JavaScript/asset files: the archive must include `welcome/`,
`_locales/`, and `config.js`. A missing `welcome/` makes the toolbar button open a
blank popup because the client redirects first installs to `/welcome/index.html`.

Package either store build with the checked scripts:

```powershell
.\extension\scripts\package-firefox.ps1
.\extension\scripts\package-chrome.ps1
```

They refuse to package when `welcome/index.html`, `_locales/en/messages.json`, or
the manifest is missing. The Firefox script also requires the data-collection
declaration.

## Mini app vs clipper

The mode is stored in `localStorage.boond_extension_mode` as soon as it is selected,
and also saved to the server as `config.browser_extension_mode`. The local value is
used while the server user config is loading, so reopening the popup does not fall
back to the persisted clipper mode. Selecting “Clipper” stores `clipper` in the same
place.

## Required server settings

Extensions have a generated origin such as:

```text
chrome-extension://<extension-id>
moz-extension://<uuid>
```

For a published Chrome extension, replace the wildcard with the assigned ID.
For Firefox, the UUID differs per installation, so the scheme wildcard is usually
needed.

```dotenv
BOOND_ALLOWED_ORIGINS=https://app.example.com
BOOND_COOKIE_SAMESITE=none
BOOND_SECURE_COOKIES=true
```

`SameSite=None` requires HTTPS. If the server is HTTP-only, extension cookie
authentication will not work in modern browsers.

The server recognises `chrome-extension://` and `moz-extension://` origins for CORS
and CSRF, so extension writes work without adding a wildcard to
`BOOND_ALLOWED_ORIGINS`. If your deployment uses an older API image, add
`chrome-extension://*,moz-extension://*` to the allowlist or deploy the current API.

## AMO / Firefox submission

The Firefox build includes the required data-collection declaration:

```json
"browser_specific_settings": {
  "gecko": {
    "id": "...",
    "data_collection_permissions": {
      "required": [
        "authenticationInfo",
        "bookmarksInfo",
        "browsingActivity",
        "personallyIdentifyingInfo",
        "websiteContent"
      ]
    }
  }
}
```

This is applied by `extension/scripts/build-manifest.cjs`, not by editing the
vendored upstream manifest. The declaration matches [`PRIVACY.md`](PRIVACY.md).

Before submitting:

1. Replace the upstream Gecko ID with your own unique ID. When rebuilding, pass it
   explicitly so a rebuild does not overwrite it:

   ```sh
   BOOND_FIREFOX_ID='boond@your-domain.example' \
   BOOND_EXTENSION_AUTHOR='your-publisher-name' \
   node extension/scripts/build-manifest.cjs . dist/firefox/prod firefox
   ```

2. Host `PRIVACY.md` at a public URL and use it as the AMO privacy-policy URL.
3. Run the manifest validator:

   ```sh
   node extension/scripts/validate-manifest.cjs extension/firefox/manifest.json
   ```

4. Package with `extension/scripts/package-firefox.ps1` (the manifest must be at ZIP
   root, and `welcome/` plus `_locales/` must be present).

If the extension later collects a new category, update the build script, validator,
privacy policy, and AMO listing together. See
[`docs/upstream-maintenance.md`](../docs/upstream-maintenance.md).

## Rebuilding

From an upstream `raindropio/app` checkout:

```sh
cp -R web/overrides/. ./          # web connection patches
cp -R extension/overrides/. ./    # extension onboarding + API resolution
npm ci --ignore-scripts
node extension/scripts/lint-overrides.cjs   # fail on undefined identifiers
BOOND_SELFHOST=true npm run build:extension:chrome
BOOND_SELFHOST=true npm run build:extension:firefox
node extension/scripts/fix-extension-bundles.cjs dist/chrome/prod
node extension/scripts/fix-extension-bundles.cjs dist/firefox/prod
node extension/scripts/build-manifest.cjs . dist/chrome/prod chrome
node extension/scripts/build-manifest.cjs . dist/firefox/prod firefox
node extension/scripts/validate-manifest.cjs dist/firefox/prod/manifest.json
```

`lint-overrides.cjs` is the popup smoke test that runs without a browser: overrides
replace whole upstream files, so dropping an import that is still used (for example
`environment` in `config/links.js`) throws while the bundle evaluates and leaves the
popup blank. Run it before every build.

`fix-extension-bundles.cjs` removes the one core-js circular import that otherwise
crashes the popup with `TypeError: r is not a function`, and changes first-run popup
launches to open the setup page in a tab instead of navigating the popup.

Copy `dist/chrome/prod` and `dist/firefox/prod` to `extension/chrome` and
`extension/firefox`.

The upstream manifest webpack entry is not used; the manifest is generated by the
script so it can include icons and locales from the source tree.

## Limitations

- CORS and cookies must be configured on the server.
- The extension is not production-ready; see the root README warning.
- Upstream UI branding remains; the store manifest is branded “Boond”.
- Bookmark thumbnails still use Raindrop’s `rdl.ink` image worker; see `PRIVACY.md`.






| `popup-probe.cjs` | `/index.html#/account/extension` renders the in-place sign-in form (email, password, submit) with no exceptions |
