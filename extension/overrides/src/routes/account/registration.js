import { API_ENDPOINT_URL } from '~data/constants/app'

export default async function registration() {
    const response = await fetch(`${API_ENDPOINT_URL}auth/config`, { credentials: 'include' })
    if (!response.ok)
        throw new Error('Registration settings unavailable')

    const config = await response.json()
    if (typeof config?.signupEnabled !== 'boolean' || typeof config.inviteRequired !== 'boolean')
        throw new Error('Invalid registration settings')
    return config
}
