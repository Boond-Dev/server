import React, { useState, useCallback, useEffect } from 'react'
import t from '~t'
import { useDispatch, useSelector } from 'react-redux'
import { API_ENDPOINT_URL } from '~data/constants/app'
import { loginWithPassword } from '~data/actions/user'
import { userStatus } from '~data/selectors/user'

import { Link, Navigate, useNavigate } from 'react-router-dom'
import { Layout, Title, Text, Label } from '~co/common/form'
import Button from '~co/common/button'
import Alert from '~co/common/alert'

// Self-hosted onboarding: the extension talks to the user's own server, which does
// not have to serve a web frontend at all. The upstream page sends people to
// <app>/account/extension (the hosted web app); sign in right here instead and let
// the app continue into the clipper.
export default function ExtensionSignIn() {
    const dispatch = useDispatch()
    const navigate = useNavigate()
    const authorized = useSelector(state=>userStatus(state).authorized)

    const [email, setEmail] = useState('')
    const [password, setPassword] = useState('')
    const [error, setError] = useState('')
    const [busy, setBusy] = useState(false)
    const [signupEnabled, setSignupEnabled] = useState(false)

    useEffect(()=>{
        fetch(`${API_ENDPOINT_URL}auth/config`, { credentials: 'include' })
            .then(r => r.ok ? r.json() : Promise.reject(new Error('config')))
            .then(config => setSignupEnabled(!!config.signupEnabled))
            .catch(()=>{})
    }, [])

    const onChangeEmail = useCallback(e=>setEmail(e.target.value), [])
    const onChangePassword = useCallback(e=>setPassword(e.target.value), [])

    const onSubmit = useCallback(e=>{
        e.preventDefault()
        setError('')

        if (!email.trim() || !password)
            return setError(`${t.s('emailOrUsername')}, ${t.s('password')}`)

        setBusy(true)
        dispatch(loginWithPassword({ email: email.trim(), password }, ({ tfa })=>{
            setBusy(false)
            if (tfa)
                return navigate(`/account/tfa/login/${tfa}`)
            // The user is refreshed by the login saga; the guard above then lets
            // the clipper take over.
            navigate('/', { replace: true })
        }, ({ errorMessage, error: code })=>{
            setBusy(false)
            setError(errorMessage || code || t.s('tryAgain'))
        }))
    }, [dispatch, navigate, email, password])

    if (authorized == 'yes')
        return <Navigate to='/' replace />

    return (
        <form onSubmit={onSubmit}>
            <Layout>
                <Title>{t.s('startToSave')}</Title>

                {error ? (
                    <Alert variant='danger'>{error}</Alert>
                ) : null}

                <Label id='login-name'>{t.s('emailOrUsername')}</Label>
                <Text
                    type='text'
                    name='email'
                    aria-labelledby='login-name'
                    autoFocus
                    required
                    inputMode='email'
                    autoComplete='username'
                    autoCapitalize='none'
                    spellCheck='false'
                    value={email}
                    onChange={onChangeEmail} />

                <Label>
                    <span id='login-password'>{t.s('password')}</span>
                    <Button
                        as={Link}
                        size='small'
                        variant='link'
                        to='/account/lost'>
                        {t.s('recoverPassword')}
                    </Button>
                </Label>
                <Text
                    type='password'
                    name='password'
                    aria-labelledby='login-password'
                    required
                    autoComplete='current-password'
                    value={password}
                    onChange={onChangePassword} />

                <Button
                    as='input'
                    type='submit'
                    variant='primary'
                    data-block
                    disabled={busy}
                    value={busy ? `${t.s('signIn')}…` : t.s('signIn')} />

                {signupEnabled ? (
                    <Button
                        as={Link}
                        to='/account/signup'
                        variant='link'
                        data-block>
                        {t.s('register')}
                    </Button>
                ) : null}
            </Layout>
        </form>
    )
}
