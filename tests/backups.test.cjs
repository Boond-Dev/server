const test = require('node:test')
const assert = require('node:assert/strict')
const { render, act } = require('./render.cjs')

const screen = api => render('web/overrides/src/routes/settings/backups/s3.js', {
    '~data/modules/api': api,
})
const button = (root, name) => root.findAllByType('Button').find(b => b.props.children === name)
const click = (root, name) => act(async () => { await button(root, name).props.onClick() })
const alerts = root => root.findAllByType('Alert').map(a => a.children.join('')).join(' ')
const bucket = root => root.findAllByType('Text')[2]

test('edits invalidate the previous test and a failed save keeps the draft', async () => {
    let destination = { configured: true, bucket: 'old' }
    const calls = []
    const root = await screen({
        _get: async () => ({ destination }),
        _put: async (_, data) => {
            calls.push('save ' + data.bucket)
            if (calls.length === 2) throw new Error('Save failed')
            destination = { ...destination, bucket: data.bucket }
            return { destination }
        },
        _post: async () => { calls.push('test ' + destination.bucket) },
    })
    await click(root, 'Test')
    assert.match(alerts(root), /connection works/)
    await act(async () => { bucket(root).props.onChange({ target: { value: 'new' } }) })
    assert.equal(button(root, 'Test').props.disabled, true)
    assert.doesNotMatch(alerts(root), /connection works/)
    assert.match(alerts(root), /Save & test/)
    await click(root, 'Save & test')
    assert.match(alerts(root), /Save failed/)
    assert.equal(bucket(root).props.value, 'new')
    assert.equal(button(root, 'Test').props.disabled, true)
    await click(root, 'Save & test')
    assert.deepEqual(calls, ['test old', 'save new', 'save new', 'test new'])
    assert.equal(button(root, 'Test').props.disabled, false)
    assert.doesNotMatch(alerts(root), /Save failed/)
})

test('a saved change hides the last test of the old destination', async () => {
    const destination = {
        configured: true, lastTestOk: true, lastTestAt: '2026-01-01T00:00:00.000Z',
        updated: '2026-01-01T00:00:00.000Z',
    }
    const root = await screen({
        _get: async () => ({ destination }),
        _put: async () => ({ destination: { ...destination, updated: '2026-01-02T00:00:00.000Z' } }),
    })
    const results = () => root.findAllByType('div').filter(d => d.children.includes('Last test: '))
    assert.equal(results().length, 1)
    await act(async () => { bucket(root).props.onChange({ target: { value: 'changed' } }) })
    assert.equal(results().length, 0)
    await click(root, 'Save')
    assert.equal(results().length, 0)
    assert.equal(button(root, 'Test').props.disabled, false)
})

test('withhold editing until a retry retrieves the saved destination', async () => {
    let attempts = 0
    const root = await screen({
        _get: async () => {
            if (++attempts === 1) throw new Error('Offline')
            return { destination: { configured: true, bucket: 'existing' } }
        },
    })
    assert.match(alerts(root), /Offline/)
    assert.equal(root.findAllByType('Text').length, 0)
    assert.ok(!button(root, 'Save'))
    await click(root, 'Retry')
    assert.doesNotMatch(alerts(root), /Offline/)
    assert.equal(bucket(root).props.value, 'existing')
    assert.equal(button(root, 'Save').props.disabled, false)
})

test('distinguish a malformed response from a first-time setup', async () => {
    let response = {}
    const root = await screen({ _get: async () => response })
    assert.ok(!button(root, 'Save'))
    response = { destination: { configured: false } }
    await click(root, 'Retry')
    assert.equal(bucket(root).props.value, '')
    assert.equal(button(root, 'Save').props.disabled, false)
    assert.equal(button(root, 'Test').props.disabled, true)
})

test('all seven text fields reference their visible label', async () => {
    const root = await screen({ _get: async () => ({ destination: { configured: false } }) })
    const fields = root.findAllByType('Text')
    const labels = root.findAllByType('Label').slice(1)
    assert.equal(fields.length, 7)
    assert.equal(new Set(labels.map(label => label.props.id)).size, 7)
    fields.forEach((field, i) => {
        assert.ok(labels[i].props.id)
        assert.equal(field.props['aria-labelledby'], labels[i].props.id)
    })
})
