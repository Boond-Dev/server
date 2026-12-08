const BOOND_RUNTIME = (typeof window !== 'undefined' && window.BOOND_CONFIG) || {}
const BOOND_ORIGIN = (typeof window !== 'undefined' && window.location) ? window.location.origin : ''
// Extension pages persist the chosen server in localStorage so the rest of the
// app can resolve links and API origins synchronously at module load.
const BOOND_STORED_ORIGIN = (
	process.env.APP_TARGET === 'extension' &&
	typeof localStorage !== 'undefined' &&
	localStorage.getItem('boond_server_url')
) || ''

const BOOND_STORED_HOST = BOOND_STORED_ORIGIN
	? (()=>{ try { return new URL(BOOND_STORED_ORIGIN).hostname } catch { return '' } })()
	: ''

export const
	APP_DOMAIN 			= BOOND_STORED_HOST || process.env.BOOND_APP_HOST || BOOND_RUNTIME.appHost || (typeof window !== 'undefined' ? window.location.hostname : 'raindrop.io')

const SELF_HOSTED_API = (BOOND_STORED_ORIGIN || process.env.BOOND_API_URL || BOOND_RUNTIME.apiUrl || BOOND_ORIGIN || '').replace(/\/+$/, '')
const SELF_HOSTED_APP = (BOOND_STORED_ORIGIN || process.env.BOOND_APP_URL || BOOND_RUNTIME.appUrl || BOOND_ORIGIN || '').replace(/\/+$/, '')

export const
	APP_BASE_URL 		= SELF_HOSTED_APP || `https://${APP_DOMAIN}`,
	PUBLIC_PAGE_BASE	= (BOOND_STORED_ORIGIN || process.env.BOOND_PUBLIC_PAGE_BASE || BOOND_RUNTIME.publicPageBase || BOOND_ORIGIN || '').replace(/\/+$/, ''),
	WORKERS_BASE_URL	= (BOOND_RUNTIME.renderBase || 'https://rdl.ink').replace(/\/+$/, ''),
	LEGACY_WORKERS_BASE_URL=`https://stella.${APP_DOMAIN}`

export const
	RECAPTCHA_SITE_KEY = '6LfB38wUAAAAAMX3VuFcriTz-Tb-qw7MD966XNnk'

function extensionStorageGet(key) {
	// Service workers have no window/localStorage. Use the global extension API
	// only (never import the polyfill here: this module is shared with the web
	// build, where loading it throws).
	const ext = (typeof browser !== 'undefined' && browser) || (typeof chrome !== 'undefined' && chrome) || null
	const area = ext && ext.storage && ext.storage.local
	if (!area || typeof area.get !== 'function')
		return Promise.resolve('')
	try {
		const result = area.get(key)
		if (result && typeof result.then === 'function')
			return result.then(data=>(data && data[key]) || '').catch(()=> '')
	} catch (e) {}
	return new Promise(resolve=>{
		try { area.get(key, data=>resolve((data && data[key]) || '')) }
		catch (e) { resolve('') }
	})
}

// Resolves the configured Boond server origin for code that cannot read
// localStorage (the MV3 background). Without this the background silently fell
// back to Raindrop's API endpoint.
export async function resolveBoondOrigin() {
	if (BOOND_STORED_ORIGIN)
		return BOOND_STORED_ORIGIN
	if (process.env.APP_TARGET !== 'extension')
		return ''
	try {
		const stored = await extensionStorageGet('boond_server_url')
		return String(stored || '').trim().replace(/\/+$/, '')
	} catch (e) {
		return ''
	}
}

export const
	API_ENDPOINT_URL 	= `${SELF_HOSTED_API || (process.env.NODE_ENV == 'production' || RAINDROP_ENVIRONMENT == 'react-native' ? 'https://api.raindrop.io' : 'http://localhost:3000')}/v1/`,
	API_RETRIES 		= 3,
	API_TIMEOUT 		= 30000,
	// Favicons come from the Boond server's own proxy (/favicon/{domain}) instead
	// of Raindrop's rdl.ink worker; keep the old worker only when no server origin
	// is known yet (first run before setup).
	FAVICON_URL 		= (SELF_HOSTED_API ? `${SELF_HOSTED_API}/favicon` : `${WORKERS_BASE_URL}/favicon`),
	RENDER_URL 			= (BOOND_RUNTIME.renderUrl || `${WORKERS_BASE_URL}/render`),
	PREVIEW_URL			= (BOOND_RUNTIME.previewUrl || 'https://preview.systems'),
	BETA_AI_URL			= process.env.NODE_ENV == 'production' ? (BOOND_RUNTIME.aiUrl || 'https://beta-ai.raindrop.io/ai') : 'http://localhost:5173/ai'