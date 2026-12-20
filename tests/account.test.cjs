const { test } = require('node:test')
const assert = require('node:assert/strict')
const { render, act } = require('./render.cjs')

const mocks = {
    '~data/constants/app': { API_ENDPOINT_URL: '/v1/' },
    '~modules/sessionStorage': { getItem: () => '' },
    'react-router-dom': { Link: 'Link', useSearchParams: () => [''] },
    'react-helmet': { Helmet: 'Helmet' },
    'react-redux': { connect: () => Component => Component },
    '~data/selectors/user': {}, '~data/actions/user': {},
    '~co/common/header': { __esModule: true, default: 'Header', Title: 'Title' },
    '~co/common/preloader': 'Preloader', '~co/overlay/dialog': {},
    '../social': 'Social', './index.module.styl': {}
}
const props = { status: {}, error: {} }
const response = config => ({ ok: true, json: async () => config })

for (const client of ['web', 'extension']) {
    const account = client + '/overrides/src/routes/account/'
    for (const route of ['signup', 'login']) {
        for (const failure of [
            async () => { throw new Error('offline') },
            async () => ({ ok: false, status: 503 }),
            async () => response({}),
            async () => ({ ok: true, json: async () => JSON.parse('{') })
        ]) {
            test(client + ' ' + route + ' retries after ' + failure, async t => {
                const fetch = t.mock.method(globalThis, 'fetch', failure)
                const root = await render(account + route + '/index.js', mocks, props)
                assert.equal(root.findAllByProps({ name: 'invite' }).length, 0)
                const retry = root.findByProps({ children: 'Retry' })
                fetch.mock.mockImplementation(async () => response({ signupEnabled: true, inviteRequired: true }))
                await act(async () => { await retry.props.onClick() })
                if (route === 'signup')
                    assert.ok(root.findByProps({ name: 'invite' }).props.required)
                else
                    assert.ok(root.findByProps({ to: '/account/signup' }))
            })
        }
    }
    test(client + ' open signup avoids third-party terms', async t => {
        t.mock.method(globalThis, 'fetch', async () => response({ signupEnabled: true, inviteRequired: false }))
        const root = await render(account + 'signup/index.js', mocks, props)
        assert.ok(root.findByProps({ type: 'submit' }))
        assert.equal(root.findAll(node => node.props.dangerouslySetInnerHTML?.__html === 'privacyTermsFull').length, 0)
    })
    test(client + ' confirmed closed signup stays closed', async t => {
        t.mock.method(globalThis, 'fetch', async () => response({ signupEnabled: false, inviteRequired: false }))
        const root = await render(account + 'signup/index.js', mocks, props)
        assert.match(root.findByType('Alert').children.join(''), /Registration is closed/)
        assert.equal(root.findAllByType('form').length, 0)
    })
}
