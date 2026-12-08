import { environment } from '~target'
import { APP_BASE_URL } from '~data/constants/app'

export default {
    app: {
        index: APP_BASE_URL,
        search: `${APP_BASE_URL}/my/0/`,
        import: `${APP_BASE_URL}/settings/import`
    },
    
    download: 'https://github.com/Boond-Dev/server/releases/latest',
    browserExtension: 'https://github.com/Boond-Dev/server/releases/latest',
    blog: 'https://blog.raindrop.io',
    home: 'https://raindrop.io',

    help: {
        index: 'https://help.raindrop.io',
        about: 'https://help.raindrop.io/about',
        'open-multiple-links': 'https://help.raindrop.io/troubleshooting/open-multiple-links',
        import: 'https://help.raindrop.io/import',
        omnibox: 'https://help.raindrop.io/using-search#searching-from-the-browser-address-bar',
        'saved-indicator': 'https://help.raindrop.io/install-extension#enabling-saved-page-indicator',
        'login-problems': 'https://help.raindrop.io/troubleshooting/login',
        changelog: 'https://help.raindrop.io/changelog',
        embed: 'https://help.raindrop.io/embed',
        publicPage: 'https://help.raindrop.io/public-page',
        collaboration: 'https://help.raindrop.io/collaboration',
        'add-bookmark': 'https://help.raindrop.io/bookmarks',
        'add-note': 'https://help.raindrop.io/bookmarks#managing-a-bookmark',
        search: 'https://help.raindrop.io/using-search',
        tfa: 'https://help.raindrop.io/authentication#two-factor-authentication-2fa',
        highlights: {
            index: 'https://help.raindrop.io/highlights',
            addExtension: 'https://help.raindrop.io/highlights/#'+(environment.includes('safari-ios') ? 'add-extension-safari-ios' : 'add-extension')
        },
        backups: {
            automatic: 'https://help.raindrop.io/export#automatic-daily-backups'
        },
        troubleshooting: {
            brokenLinks: {
                modes: 'https://help.raindrop.io/broken-links#reducing-false-positives',
            }
        },
        stella: {
            index: 'https://help.raindrop.io/stella',
        }
    },

    pro: {
        'buy': 'https://github.com/Boond-Dev/server',
        'frame': 'https://github.com/Boond-Dev/server',
        'compare': 'https://github.com/Boond-Dev/server',
        'faq': 'https://github.com/Boond-Dev/server',
        'help-learn-more': 'https://github.com/Boond-Dev/server'
    },

    dev: {
        index: 'https://developer.raindrop.io',
        terms: 'https://developer.raindrop.io/terms',
        token: 'https://developer.raindrop.io/v1/authentication/token',
        github:'https://github.com/raindropio'
    }
}
