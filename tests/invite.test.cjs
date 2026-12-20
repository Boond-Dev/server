const test = require('node:test')
const assert = require('node:assert/strict')
const { render, act } = require('./render.cjs')

for (const client of ['web', 'extension']) {
    for (const outcome of ['unavailable', 'denied', 'cancelled', 'copied']) {
        test(`${client} invite clipboard ${outcome}`, async t => {
            const link = 'https://example.org/invite/one'
            const writes = []
            const clipboard = outcome === 'unavailable' ? undefined : {
                async writeText(value) {
                    writes.push(value)
                    if (outcome === 'denied') throw new Error('Denied')
                },
            }
            const original = Object.getOwnPropertyDescriptor(globalThis, 'navigator')
            Object.defineProperty(globalThis, 'navigator', { configurable: true, value: { clipboard } })
            t.after(() => {
                if (original) Object.defineProperty(globalThis, 'navigator', original)
                else delete globalThis.navigator
            })

            const prompts = []
            async function Prompt(title, value, options) {
                prompts.push({ value, options })
                return outcome === 'cancelled' ? false : value
            }
            let complete
            const root = await render(`${client}/overrides/src/co/collections/sharing/collaborators/invite/view.js`, {
                '~co/overlay/dialog': { Prompt, Error },
                '~config/links': { help: { collaboration: '#' } },
            }, {
                access: { level: 3 },
                onInvite: (role, callback) => { complete = callback },
            })
            const submit = () => root.findByProps({ type: 'submit' })
            await act(async () => root.findByType('form').props.onSubmit({ preventDefault() {} }))
            assert.equal(submit().props.disabled, true)
            await act(async () => complete(link))
            assert.equal(submit().props.disabled, false)
            for (const radio of root.findAllByType('Radio')) assert.equal(radio.props.disabled, false)
            assert.deepEqual(writes, ['denied', 'copied'].includes(outcome) ? [link] : [])
            if (['unavailable', 'denied'].includes(outcome)) {
                assert.equal(prompts.length, 2)
                assert.equal(prompts[1].value, link)
                assert.match(prompts[1].options.description, /manually/)
            } else assert.equal(prompts.length, 1)
        })
    }
}
