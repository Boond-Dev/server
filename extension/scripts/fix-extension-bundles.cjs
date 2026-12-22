#!/usr/bin/env node
// Apply Boond's small, bundle-level compatibility fixes after webpack.
//
// 1. core-js's globalThis helper imports a module that imports it back. In the
//    minified extension bundle this can leave an empty export object, producing
//    "TypeError: r is not a function" and a blank popup. Drop that one import;
//    the helper itself and the other core-js entry points remain.
// 2. A fresh extension popup should open the setup page in a tab instead of
//    navigating the tiny popup window. This also avoids a blank panel when the
//    popup is closed during navigation.
const fs = require('fs')
const path = require('path')

const dir = path.resolve(process.argv[2] || 'dist/firefox/prod')
const appFile = path.join(dir, 'assets/app.js')
const bgFile = path.join(dir, 'background.js')

function read(file) {
    if (!fs.existsSync(file))
        throw new Error(`missing ${file}`)
    return fs.readFileSync(file, 'utf8')
}

function write(file, text) {
    fs.writeFileSync(file, text)
}

function removeCoreJSCycle(file) {
    let text = read(file)
    const before = text
    // The helper's module ID varies with the checkout path. Identify it by
    // its global object check so unrelated imports keep their side effects.
    const helper = /(\d+\(e,t,([a-z])\)\{)(?:\2\(24007\);)?(?=var [a-z]=function\(e\)\{return e&&e\.Math==Math&&e\};e\.exports=[a-z]\("object"==typeof globalThis)/g
    if (Array.from(text.matchAll(helper)).length !== 1)
        throw new Error('Expected one core-js global object helper in ' + file)
    text = text.replace(helper, '$1')
    if (text === before) {
        return
    }
    write(file, text)
}

function fixPopupBootstrap(file) {
    let text = read(file)
    const old = '"undefined"==typeof localStorage||localStorage.getItem("boond_server_url")||window.location.replace("/welcome/index.html");'
    const replacement = [
        '(function(){try{',
        'if("undefined"==typeof localStorage||localStorage.getItem("boond_server_url"))return;',
        'var x="undefined"!=typeof browser?browser:"undefined"!=typeof chrome?chrome:null,',
        'u=x&&x.runtime&&x.runtime.getURL?x.runtime.getURL("/welcome/index.html"):"/welcome/index.html";',
        'if(x&&x.tabs&&x.tabs.create&&/[?&]action|sidepanel\\.html/.test(location.search+location.pathname)){',
        'x.tabs.create({url:u,active:!0});setTimeout(function(){window.close()},50)',
        '}else window.location.replace("/welcome/index.html")',
        '}catch(e){window.location.replace("/welcome/index.html")}})();'
    ].join('')
    if (!text.includes(old))
        return
    write(file, text.replace(old, replacement))
    console.log(`patched popup bootstrap in ${file}`)
}

removeCoreJSCycle(appFile)
removeCoreJSCycle(bgFile)
fixPopupBootstrap(appFile)
console.log(`patched ${dir}`)
