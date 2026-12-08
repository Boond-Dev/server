const BOOND_RUNTIME = (typeof window !== 'undefined' && window.BOOND_CONFIG) || {}
const BOOND_ORIGIN = (typeof window !== 'undefined' && window.location) ? window.location.origin : ''

export const
	APP_DOMAIN 			= process.env.BOOND_APP_HOST || BOOND_RUNTIME.appHost || (typeof window !== 'undefined' ? window.location.hostname : 'raindrop.io')

const SELF_HOSTED_API = (process.env.BOOND_API_URL || BOOND_RUNTIME.apiUrl || BOOND_ORIGIN || '').replace(/\/+$/, '')
const SELF_HOSTED_APP = (process.env.BOOND_APP_URL || BOOND_RUNTIME.appUrl || BOOND_ORIGIN || '').replace(/\/+$/, '')

export const
	APP_BASE_URL 		= SELF_HOSTED_APP || `https://${APP_DOMAIN}`,
	PUBLIC_PAGE_BASE	= (process.env.BOOND_PUBLIC_PAGE_BASE || BOOND_RUNTIME.publicPageBase || BOOND_ORIGIN || '').replace(/\/+$/, ''),
	WORKERS_BASE_URL	= (BOOND_RUNTIME.renderBase || 'https://rdl.ink').replace(/\/+$/, ''),
	LEGACY_WORKERS_BASE_URL=`https://stella.${APP_DOMAIN}`

export const
	RECAPTCHA_SITE_KEY = '6LfB38wUAAAAAMX3VuFcriTz-Tb-qw7MD966XNnk'

export const
	API_ENDPOINT_URL 	= `${SELF_HOSTED_API || (process.env.NODE_ENV == 'production' || RAINDROP_ENVIRONMENT == 'react-native' ? 'https://api.raindrop.io' : 'http://localhost:3000')}/v1/`,
	API_RETRIES 		= 3,
	API_TIMEOUT 		= 30000,
	// Favicons come from the Boond server's own proxy (/favicon/{domain}) instead
	// of Raindrop's rdl.ink worker; keep the old worker only when no server origin
	// is known.
	FAVICON_URL 		= (SELF_HOSTED_API ? `${SELF_HOSTED_API}/favicon` : `${WORKERS_BASE_URL}/favicon`),
	RENDER_URL 			= (BOOND_RUNTIME.renderUrl || `${WORKERS_BASE_URL}/render`),
	PREVIEW_URL			= (BOOND_RUNTIME.previewUrl || 'https://preview.systems'),
	BETA_AI_URL			= process.env.NODE_ENV == 'production' ? (BOOND_RUNTIME.aiUrl || 'https://beta-ai.raindrop.io/ai') : 'http://localhost:5173/ai'