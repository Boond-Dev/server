const test = require('node:test')
const assert = require('node:assert/strict')
const { readFileSync } = require('node:fs')
const path = require('node:path')
const { render, act } = require('./render.cjs')
const source = file => readFileSync(path.join(__dirname, '..', file), 'utf8')
const extension = 'extension/overrides/src/'
const welcome = extension + 'assets/target/extension/welcome/'
const server = import('data:text/javascript,' + encodeURIComponent(source(welcome + 'server.js')))

test('API check rejects the web fallback, other JSON and an unreachable host', async t => {
    const { checkServer, normalizeServerURL } = await server
    const origin = normalizeServerURL('api.example.org/')
    assert.equal(origin, 'https://api.example.org')
    assert.throws(() => normalizeServerURL('https://'), /not a valid URL/)
    const fetch = t.mock.method(globalThis, 'fetch', async () => new Response('<html>'))
    await assert.rejects(checkServer(origin), /API address/)
    fetch.mock.mockImplementation(async () => Response.json({ status: 'ok' }))
    await assert.rejects(checkServer(origin), /API address/)
    fetch.mock.mockImplementation(async () => { throw new Error('offline') })
    await assert.rejects(checkServer(origin), /Could not reach/)
    const config = { signupEnabled: false, inviteRequired: false }
    fetch.mock.mockImplementation(async () => Response.json(config))
    assert.deepEqual(await checkServer(origin), config)
    const [url, options] = fetch.mock.calls[0].arguments
    assert.equal(url, origin + '/v1/auth/config')
    assert.equal(options.redirect, 'error')
    assert.equal(options.credentials, 'omit')
    assert.ok(options.signal)
})

test('settings displays the original error and preserves the previous server', async t => {
    let message
    const writes = []
    const root = await render(extension + 'routes/settings/extension/server/index.js', {
        '~assets/target/extension/welcome/server': await server,
        '~co/overlay/dialog': { Error: async err => { message = err.message } },
        '~target/extension/browser': {
            permissions: { request: async () => true },
            storage: { local: { set: async obj => writes.push(obj) } }
        },
        '~co/common/form': {
            Title: 'Title', Label: 'Label', SubLabel: 'SubLabel', Text: 'Text', Separator: 'Separator'
        }
    })
    const save = () => act(async () => root.findByType('Button').props.onClick())
    await act(async () => root.findByType('Text').props.onChange({ target: { value: 'https://' } }))
    await save()
    assert.match(message, /not a valid URL/)
    t.mock.method(globalThis, 'fetch', async () => new Response('<html>'))
    await act(async () => root.findByType('Text').props.onChange({ target: { value: 'site.example.org' } }))
    await save()
    assert.match(message, /API address/)
    assert.deepEqual(writes, [])
    assert.equal(root.findByType('Button').props.disabled, false)
})

test('welcome setup blocks the slides and submits through a form to the checked API', () => {
    const html = source(welcome + 'index.html')
    const js = source(welcome + 'logic.js')
    assert.match(html, /aria-modal="true"/)
    assert.match(html, /<form novalidate>[^]*id="save-server" type="submit"[^]*<\/form>/)
    assert.match(js, /sibling.inert = true\s+input.focus\(\)/)
    assert.match(js, /addEventListener\('submit'[^]*await checkServer\(origin\)[^]*localStorage.setItem/)
    assert.match(html, /href="\/index.html#\/account\/signup"/)
    assert.match(js, /hidden = !config.signupEnabled/)
    const routes = source(extension + 'routes/account/index.js')
    assert.match(routes, /path='lost' element=\{<Lost/)
    assert.match(routes, /path='tfa\/revoke\/:token' element=\{<TfaRevoke/)
})

for (const client of ['web', 'extension']) {
    test(client + ' login inputs have separate visible labels and allow zoom', () => {
        const base = client + '/overrides/src/'
        const login = source(base + 'routes/account/login/index.js')
        for (const id of ['login-name', 'login-password']) {
            assert.ok(login.includes("id='" + id + "'"))
            assert.ok(login.includes("aria-labelledby='" + id + "'"))
        }
        assert.doesNotMatch(login, /tabIndex='1'/)
        assert.doesNotMatch(source(base + 'index.ejs'), /user-scalable|maximum-scale/)
    })
}

test('the standalone extension form labels the password in rendered markup', () => {
    const form = source(extension + 'routes/account/extension/index.js')
    assert.match(form, /<Label>\s*<span id='login-password'>/)
    assert.match(form, /name='password'\s+aria-labelledby='login-password'/)
    assert.doesNotMatch(form, /\$<span/)
})

function backup(props, api = {}) {
    return render('web/overrides/src/routes/settings/backups/files/item.js', {
        'react-redux': { useDispatch: () => () => {} },
        '~data/constants/app': { API_ENDPOINT_URL: '/v1/' },
        '~data/modules/api': api,
        '~data/actions/backups': { load: () => ({}) },
        '~co/common/list': { Item: 'Item', ItemTitle: 'ItemTitle' },
        '~modules/format/date': { LongDateTime: 'LongDateTime' }
    }, { _id: 'one', ...props })
}

test('unavailable backup rows have no download actions', async () => {
    for (const status of ['queued', 'failed']) {
        const root = await backup({ status, error: status === 'failed' && 'Storage full' })
        assert.equal(root.findAllByProps({ download: true }).length, 0)
        if (status === 'failed') assert.equal(root.findByProps({ role: 'alert' }).children[0], 'Storage full')
    }
})

test('legacy and pending backups do not offer an unsafe remote action', async () => {
    for (const props of [{remoteUnknown: true, remoteError: 'Verify legacy copy'}, {remoteError: 'S3 upload pending'}, {deletePending: true}]) {
        const root = await backup({ status: 'ready', destination: 'user', ...props })
        assert.equal(root.findAllByProps({ children: 'Refresh' }).length, 1)
        assert.equal(root.findAllByProps({ download: true }).length, props.deletePending ? 0 : 3)
    }
})

test('failed S3 uploads keep the local ZIP and offer retry with inline errors', async () => {
    const root = await backup({ status: 'ready', destination: 'user', remoteError: 'Offline' }, {
        _post: async () => { throw new Error('Retry failed') }
    })
    assert.ok(root.findByProps({ href: '/v1/backup/one.zip' }))
    await act(async () => root.findByProps({ children: 'Retry S3 upload' }).props.onClick())
    assert.match(root.findByProps({ role: 'alert' }).children[0], /Retry failed/)
    assert.equal(root.findByProps({ children: 'Retry S3 upload' }).props.disabled, false)
})

test('public links show clipboard success and manual fallback', async t => {
    const original = Object.getOwnPropertyDescriptor(globalThis, 'navigator')
    const clipboard = { writeText: async () => {} }
    Object.defineProperty(globalThis, 'navigator', { configurable: true, value: { clipboard } })
    t.after(() => {
        if (original) Object.defineProperty(globalThis, 'navigator', original)
        else delete globalThis.navigator
    })
    const root = await render('web/overrides/src/co/collections/sharing/public/link.js', {
        'react-redux': { useSelector: () => ({ name: 'alice' }) },
        '~data/selectors/user': {},
        '~data/constants/app': { PUBLIC_PAGE_BASE: 'https://api.example.org' }
    }, { collection: { _id: 42, public: true } })
    const copy = () => act(async () => root.findByProps({ variant: 'primary' }).props.onClick())
    await copy()
    assert.match(root.findByProps({ role: 'status' }).children[0], /copied/)
    clipboard.writeText = async () => { throw new Error('denied') }
    await copy()
    assert.match(root.findByProps({ role: 'status' }).children[0], /manually/)
})
