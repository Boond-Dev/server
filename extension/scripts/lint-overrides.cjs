#!/usr/bin/env node
// Guard against undefined identifiers in the extension overrides.
//
// Overrides replace whole upstream files. When one is edited it is easy to drop
// an import that is still used (that shipped once: `environment` in
// config/links.js, which threw during bundle evaluation and left the popup
// blank). ESLint's no-undef catches that statically, without a browser.
//
// Parsing errors are reported as warnings only: espree fails on newer syntax
// (class fields) that webpack's babel pipeline handles fine.
//
// Usage: node extension/scripts/lint-overrides.cjs
const path = require('path')
const { createRequire } = require('module')

const repo = path.resolve(__dirname, '..', '..')
const srcDir = path.join(repo, 'extension', 'overrides', 'src')

// ESLint lives in the upstream checkout used to build the bundles.
const requireFromBuild = createRequire(path.join(repo, '.webbuild', 'package.json'))
let ESLint
try {
    ESLint = requireFromBuild('eslint').ESLint
} catch (e) {
    console.error('eslint not found in .webbuild/node_modules; run npm ci there first')
    process.exit(2)
}

// The highlights bundle is a prebuilt artifact checked in verbatim, not source.
const IGNORE = ['assets/languages/**', '**/highlights/highlight.js']

async function main() {
    const eslint = new ESLint({
        cwd: srcDir,
        useEslintrc: false,
        ignore: true,
        overrideConfig: {
            root: true,
            ignorePatterns: IGNORE,
            parserOptions: {
                ecmaVersion: 2020,
                sourceType: 'module',
                ecmaFeatures: { jsx: true }
            },
            env: { browser: true, es2021: true, node: true },
            globals: {
                RAINDROP_ENVIRONMENT: 'readonly',
                process: 'readonly',
                chrome: 'readonly',
                browser: 'readonly'
            },
            rules: { 'no-undef': 'error' }
        }
    })

    const results = await eslint.lintFiles('**/*.js')

    const undefinedRefs = []
    let parseWarnings = 0
    for (const file of results) {
        for (const m of file.messages) {
            const where = `${path.relative(repo, file.filePath)}:${m.line}:${m.column}`
            if (m.ruleId === 'no-undef')
                undefinedRefs.push(`${where}  ${m.message}`)
            else if (m.fatal) {
                parseWarnings++
                console.warn(`warning: could not parse ${where} ${m.message}`)
            }
        }
    }

    if (undefinedRefs.length) {
        console.error(`\n${undefinedRefs.length} undefined identifier(s) in extension overrides:`)
        for (const line of undefinedRefs) console.error('  ' + line)
        console.error('\nAdd the missing import (or remove the usage) before building.')
        process.exit(1)
    }

    console.log(`OK ${results.length} override file(s) checked` + (parseWarnings ? ` (${parseWarnings} unparsed)` : ''))
}

main().catch(e => { console.error(e); process.exit(1) })
