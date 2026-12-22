import React from 'react'
import { Route, Navigate } from 'react-router-dom'

import Layout from './layout'
import Redirect from './redirect'
import Login from './login'
import Signup from './signup'
import Lost from './lost'
import TfaRevoke from './tfa/revoke'
import TfaLogin from './tfa/login'

// Self-hosted extension: everything the upstream account area routes to the hosted
// web app (which a server owner may not run at all) is served by the extension's
// own pages. `extension` renders an in-place sign-in form instead of opening
// <app>/account/extension in a tab, and there is no protected web-only page.
export default function PageAccount() {
    return (
        <Route element={<Layout />}>
            <Route element={<Redirect />}>
                <Route index element={<Navigate replace to='extension' />} />
                <Route path='*' element={<Login />} />
                <Route path='extension' element={<Login />} />
                <Route path='login' element={<Login />} />
                <Route path='signup' element={<Signup />} />
                <Route path='lost' element={<Lost />} />
                <Route path='tfa/revoke/:token' element={<TfaRevoke />} />
                <Route path='tfa/login/:token' element={<TfaLogin />} />
            </Route>
        </Route>
    )
}
