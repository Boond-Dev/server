const { test } = require('node:test')
const assert = require('node:assert/strict')
const { readFileSync } = require('node:fs')
const path = require('node:path')
const { transform } = require('sucrase')

for (const client of ['web','extension']) {
    test(client + ' commits the original file with one stable receipt and no destructive client writes', () => {
        const src = readFileSync(path.join(__dirname, '..', client, 'overrides/src/data/sagas/import.js'), 'utf8')
        const { code } = transform(src, { transforms: ['imports'] })
        const modules = {
            'redux-saga/effects': {
                takeLatest: (_, handler) => handler, takeLeading: (_, handler) => handler,
                select: fn => fn, call: (_, ...args) => args, put: action => action
            },
            '../constants/import': new Proxy({}, {get: (_, key) => key}),
            '../modules/api': { upload: () => {} },
            './collections/items': { loadCollections: () => 'reload' }
        }
        const exports = {}
        new Function('require', 'exports', code)(name => modules[name], exports)
        const watchers = exports.default()
        const upload = watchers.next().value
        const save = watchers.next().value
        const reset = watchers.next().value
        const file = { name: 'backup.zip' }
        const preview = upload({ file })
        assert.equal(preview.next().value[0], 'import/file')
        const importId = 'a'.repeat(32)
        const count = { bookmarks: 501, folders: 3 }
        preview.next({ items: [{}], count, importId })
        const state = { mode: 'from_scratch', file: { count } }
        const attempt = () => {
            const job = save({})
            assert.equal(job.next().value({import: state}), state)
            assert.deepEqual(job.next(state).value, ['import/commit', {import: file, importId, mode: state.mode}, { timeout: 0 }, 3])
            return job
        }
        assert.match(attempt().throw(new Error('offline')).value.error.message, /offline/)
        const retry = attempt()
        assert.equal(retry.next().value.bookmarks, 501)
        assert.equal(retry.next().value, 'reload')
        reset().next()
        const stale = save({})
        stale.next()
        assert.match(stale.next(state).value.error.message, /Select the file again/)
    })
}
