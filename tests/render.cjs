// Exercise override components without loading the upstream webpack application.
const React = require('react')
const { create, act } = require('react-test-renderer')
const { transform } = require('sucrase')
const { readFileSync } = require('node:fs')
const path = require('node:path')

async function render(file, mocks = {}, props = {}) {
    const modules = {
        react: React,
        '~t': { s: key => key, format: key => key },
        '~co/common/form': {
            Layout: 'Layout', Label: 'Label', Text: 'Text', Checkbox: 'Checkbox',
            Radio: 'Radio', Title: 'Title', Buttons: 'Buttons'
        },
        '~co/common/button': 'Button',
        '~co/common/alert': 'Alert',
        '~co/common/icon': 'Icon',
        ...mocks
    }
    function load(filename) {
        const { code } = transform(readFileSync(filename, 'utf8'), {
            transforms: ['jsx', 'imports'], production: true
        })
        const exports = {}
        function resolve(id) {
            if (Object.hasOwn(modules, id)) return modules[id]
            if (id.startsWith('.')) return load(require.resolve(path.resolve(path.dirname(filename), id)))
            throw new Error('Missing component mock for ' + id)
        }
        new Function('require', 'exports', code)(resolve, exports)
        return exports
    }
    const Component = load(path.resolve(__dirname, '..', file)).default
    let tree
    await act(async () => { tree = create(React.createElement(Component, props)) })
    return tree.root
}

module.exports = { render, act }
