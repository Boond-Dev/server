export function normalizeServerURL(raw) {
    let value = String(raw || '').trim()
    if (!value)
        throw new Error('Enter your Boond server URL')
    if (!/^[a-z]+:\/\//i.test(value))
        value = 'https://' + value
    let url
    try {
        url = new URL(value)
    } catch {
        throw new Error('That is not a valid URL')
    }
    if (url.protocol !== 'http:' && url.protocol !== 'https:')
        throw new Error('Use an http:// or https:// URL')
    return url.origin
}

// The web frontend can return a successful HTML fallback for any path.
export async function checkServer(origin) {
    const controller = new AbortController()
    const timer = setTimeout(() => controller.abort(), 10000)
    try {
        const response = await fetch(origin + '/v1/auth/config', {
            credentials: 'omit', redirect: 'error', cache: 'no-store', signal: controller.signal
        })
        const config = response.ok && await response.json().catch(() => null)
        if (typeof config?.signupEnabled === 'boolean' && typeof config.inviteRequired === 'boolean')
            return config
    } catch {
        throw new Error('Could not reach that Boond API. Check the address and connection.')
    } finally {
        clearTimeout(timer)
    }
    throw new Error('Enter the Boond API address. The web app address cannot be used here.')
}
