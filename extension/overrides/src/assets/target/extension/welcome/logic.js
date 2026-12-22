import { normalizeServerURL, checkServer } from './server.js'

function debounce(func, wait, immediate) {
    let timeout
    return function executedFunction() {
        const later = ()=>{
            timeout = null
            if (!immediate) func.apply(this, arguments)
        }

        const callNow = immediate && !timeout
        clearTimeout(timeout)
        timeout = setTimeout(later, wait)
        if (callNow) func.apply(this, arguments)
    }
}

function detectSystem() {
    if (navigator.appVersion.indexOf('Win')!=-1) return 'windows'
    if (navigator.appVersion.indexOf('Mac')!=-1) return 'macos'
    if (navigator.appVersion.indexOf('X11')!=-1 ||
        navigator.appVersion.indexOf('Linux')!=-1) return 'linux'
    return ''
}

function detectBrowser(){ 
    let userAgent = navigator.userAgent;
    
    if ('brave' in navigator)
        return 'brave'
    if(userAgent.match(/firefox|fxios/i))
        return 'firefox'
    else if(userAgent.match(/opr\//i))
        return 'opera'
    else if(userAgent.match(/edg/i))
        return 'edge'
    else if(userAgent.match(/chrome|chromium|crios/i))
        return 'chrome'
    else if(userAgent.match(/safari/i))
        return 'safari'
    
    return ''
}

const scrollByPage = debounce((right)=>{
    window.scrollTo({
        top: 0,
        left: window.scrollX + (window.innerWidth * (right ? 1 : -1)),
        behavior: 'smooth'
    })
}, 300, true)

async function requestServerPermission(origin) {
    const ext = typeof browser !== 'undefined' ? browser : chrome
    if (!ext || !ext.permissions || !ext.permissions.request)
        return true
    try {
        return await ext.permissions.request({ origins: [`*://${new URL(origin).hostname}/*`] })
    } catch {
        return false
    }
}

async function requestTabsPermission() {
    const ext = typeof browser !== 'undefined' ? browser : chrome
    if (!ext || !ext.permissions || !ext.permissions.request)
        return
    try {
        await ext.permissions.request({ permissions: ['tabs'] })
    } catch {
        // Optional: without it the saved-page checkmark is unavailable.
    }
}

function initServerSetup() {
    const setup = document.querySelector('#server-setup')
    if (!setup)
        return

    const input = document.querySelector('#server-url')
    const error = document.querySelector('#server-error')
    const button = document.querySelector('#save-server')
    const configured = localStorage.getItem('boond_server_url')

    if (configured)
        return false

    setup.hidden = false
    for (const sibling of document.body.children)
        if (sibling !== setup) sibling.inert = true
    input.focus()
    setup.querySelector('form').addEventListener('submit', async event=>{
        event.preventDefault()
        if (button.disabled) return
        error.textContent = ''
        button.disabled = true
        try {
            const origin = normalizeServerURL(input.value)
            const granted = await requestServerPermission(origin)
            if (!granted)
                throw new Error('Allow access to this server to continue')
            await requestTabsPermission()
            await checkServer(origin)
            const ext = typeof browser !== 'undefined' ? browser : chrome
            await ext.storage.local.set({ boond_server_url: origin })
            localStorage.setItem('boond_server_url', origin)
            window.location.replace('/index.html')
        } catch (e) {
            input.focus()
            error.textContent = e.message || 'Could not save that URL'
        } finally {
            button.disabled = false
        }
    })
    return true
}

window.onload = ()=>{
    if (initServerSetup()) return
    checkServer(localStorage.getItem('boond_server_url')).then(config=>{
        document.querySelector('#welcome-signup').hidden = !config.signupEnabled
    }).catch(()=>{})

    //browser detection
    document.documentElement.classList.add(detectSystem())
    document.documentElement.classList.add(detectBrowser())
    document.querySelectorAll('.browser-name').forEach(e=>e.innerText=detectBrowser())

    //tabs permission request button
    document.querySelectorAll('.request-tabs-permission').forEach(elem=>
        elem.addEventListener('click', e=>{
            e.preventDefault();
            ('chrome' in window ? window.chrome : window.browser).permissions.request({ permissions: ['tabs'] })
        })
    )

    //update authenticated status class
    async function updateAuthenticatedClass() {
        const server = localStorage.getItem('boond_server_url')
        if (!server) {
            document.documentElement.classList.remove('authenticated')
            return
        }
        const res = await fetch(server.replace(/\/+$/, '') + '/v1/user', { credentials: 'include' } )
        const { result } = await res.json()
        if (result) 
            document.documentElement.classList.add('authenticated')
        else
            document.documentElement.classList.remove('authenticated')
    }
    updateAuthenticatedClass().then(()=>{}).catch(console.error)
    window.addEventListener('focus', updateAuthenticatedClass)

    //slides intersection
    const slides = document.querySelectorAll('.slide')

    const observer = new IntersectionObserver(entries=>{
        entries.forEach(entry=>{
            entry.target.style.setProperty('--intersection-ratio', entry.intersectionRatio >= 0.9 ? 1 : entry.intersectionRatio.toFixed(1))
            if (entry.intersectionRatio >= 0.9)
                history.replaceState({}, '', `#${entry.target.id}`)
        })
    }, { rootMargin: '0px', threshold: [0.0, 0.1, 0.2, 0.3, 0.4, 0.5, 0.6, 0.7, 0.8, 0.9, 1.0] })

    slides.forEach(slide => {
        observer.observe(slide)
    })

    //unhide
    function unHideAnchor() {
        if (location.hash) {
            const anchor = document.querySelector(location.hash)
            if (anchor.hidden){
                anchor.removeAttribute('hidden')
                anchor.scrollIntoView({ behavior: 'smooth', block: 'end', inline: 'nearest' })
            }
        }
    }

    window.addEventListener('hashchange', unHideAnchor)
    unHideAnchor()

    //wheel
    document.documentElement.addEventListener('wheel', e=>{
        if (window.innerHeight < document.documentElement.scrollHeight)
            return
        e.preventDefault()
        scrollByPage(e.deltaY >= 0)
    }, { passive: false })

    //nav
    const navLeft = document.querySelector('#nav-left')
    const navRight = document.querySelector('#nav-right')

    navLeft.addEventListener('click', e=>{
        e.preventDefault()
        scrollByPage(false)
    })

    navRight.addEventListener('click', e=>{
        e.preventDefault()
        scrollByPage(true)
    })

    const updateNavVisibility = ()=>{
        navLeft.hidden = window.scrollX <= 0
        navRight.hidden = window.scrollX >= document.documentElement.scrollWidth - window.innerWidth
    }
    updateNavVisibility()
    window.addEventListener('scroll', updateNavVisibility)

    document.querySelector('#decline-uninstall').addEventListener('click', e=>{
        e.preventDefault()
        browser.management.uninstallSelf({ showConfirmDialog: false })
    })
}