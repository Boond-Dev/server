const { test } = require('node:test')
const { readdirSync, readFileSync } = require('node:fs')
const path = require('node:path')
const { transform } = require('sucrase')

for (const client of ['web', 'extension']) {
    test(client + ' overrides compile including class field syntax', () => {
        const dir = path.join(__dirname, '..', client, 'overrides', 'src')
        for (const file of readdirSync(dir, { recursive: true })) {
            if (!file.endsWith('.js') || file.endsWith('highlights/highlight.js'.replaceAll('/', path.sep)))
                continue
            transform(readFileSync(path.join(dir, file), 'utf8'), {
                filePath: file, transforms: ['jsx', 'imports']
            })
        }
    })
}
