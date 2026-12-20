const test = require('node:test')
const assert = require('node:assert/strict')
const fs = require('node:fs')
const path = require('node:path')

for (const client of ['web', 'extension']) {
    const page = path.join(__dirname, '..', client, 'overrides/src/assets/target/extension/welcome/index.html')
    const html = fs.readFileSync(page, 'utf8')
    test(`${client} welcome page names setup and navigation controls`, () => {
        assert.match(html, /<label for="server-url">Server URL<\/label>/)
        assert.match(html, /<button id="nav-left"[^>]*aria-label="Previous slide"/)
        assert.match(html, /<button id="nav-right"[^>]*aria-label="Next slide"/)
    })
    test(`${client} welcome page supports zoom and scrolling on short screens`, () => {
        const viewport = html.match(/<meta name="viewport"[^>]*>/)[0]
        assert.doesNotMatch(viewport, /maximum-scale|user-scalable/)
        const setup = html.match(/<div id="server-setup"[^>]*>/)[0]
        assert.match(setup, /overflow:auto/)
        assert.match(html, /<div id="server-setup"[^>]*>\s*<div style="[^"]*margin:auto/)
    })
}
