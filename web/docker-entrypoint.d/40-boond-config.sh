#!/bin/sh
set -eu

# Values come from the environment; they are interpolated into a JavaScript
# object literal, so backslashes, quotes and newlines must be escaped or a stray
# character breaks the bundle (or injects code).
escape() {
    printf '%s' "${1:-}" \
        | tr -d '\r' \
        | sed -e 's/\\/\\\\/g' -e 's/"/\\"/g' \
        | sed -e ':a' -e 'N' -e '$!ba' -e 's/\n/\\n/g'
}

cat > /usr/share/nginx/html/config.js <<EOF
window.BOOND_CONFIG = {
  apiUrl: "$(escape "${BOOND_API_URL:-}")",
  appUrl: "$(escape "${BOOND_APP_URL:-}")",
  publicPageBase: "$(escape "${BOOND_PUBLIC_PAGE_BASE:-}")",
  appHost: "$(escape "${BOOND_APP_HOST:-}")",
  renderBase: "$(escape "${BOOND_RENDER_BASE:-}")",
  renderUrl: "$(escape "${BOOND_RENDER_URL:-}")",
  previewUrl: "$(escape "${BOOND_PREVIEW_URL:-}")",
  aiUrl: "$(escape "${BOOND_AI_URL:-}")"
};
EOF
