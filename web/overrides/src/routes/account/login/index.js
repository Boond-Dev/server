import React, { useState, useCallback, useMemo, useEffect } from 'react'
import t from '~t'
import { API_ENDPOINT_URL } from '~data/constants/app'
import sessionStorage from '~modules/sessionStorage'

import { Helmet } from 'react-helmet'
import { Link, useSearchParams } from 'react-router-dom'
import { Layout, Text, Label } from '~co/common/form'
import Button from '~co/common/button'
import Social from '../social'
import registration from '../registration'
import Alert from '~co/common/alert'

export default function AccountLogin() {
    const [email, setEmail] = useState('')
    const [password, setPassword] = useState('')
    const [config, setConfig] = useState(null)
    const [search] = useSearchParams()
    const redirect = sessionStorage.getItem('redirect') || ''

    const loadConfig = useCallback(()=>{
        setConfig(null)
        return registration().then(setConfig, () => setConfig({ unavailable: true }))
    }, [])
    useEffect(()=>{ loadConfig() }, [loadConfig])

    const error = useMemo(()=>{
        const { error } = Object.fromEntries(new URLSearchParams(search))||{}
        return error
    }, [search])

    const onChangeEmailField = useCallback(e=>setEmail(e.target.value), [])
    const onChangePasswordField = useCallback(e=>setPassword(e.target.value), [])

    return (
        <form method='POST' action={`${API_ENDPOINT_URL}auth/email/login`}>
            <Helmet><title>{t.s('signIn')}</title></Helmet>

            <Layout>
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
                    autoCapitalize='none'
                    spellCheck='false'
                    value={email}
                    onChange={onChangeEmailField} />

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
                    value={password}
                    onChange={onChangePasswordField} />

                <input type='hidden' name='redirect' value={redirect} />

                <Button
                    as='input'
                    type='submit'
                    variant='primary'
                    data-block
                    value={t.s('signIn')} />

                <Social />

                {config?.unavailable && (
                    <Alert variant='warning'>
                        Could not load registration settings.
                        <Button as='button' type='button' onClick={loadConfig}>Retry</Button>
                    </Alert>
                )}
                {config?.signupEnabled && (
                    <Button
                        as={Link}
                        to='/account/signup'
                        variant='link'
                        data-block>
                        {t.s('register')}
                    </Button>
                )}
            </Layout>
        </form>
    )
}
