import React, { useState, useCallback, useMemo } from 'react'
import t from '~t'
import { API_ENDPOINT_URL } from '~data/constants/app'
import links from '~config/links'
import sessionStorage from '~modules/sessionStorage'

import { Link, useParams, useSearchParams } from 'react-router-dom'
import { Helmet } from 'react-helmet'
import { Layout, Text, Buttons, Separator } from '~co/common/form'
import Button from '~co/common/button'
import Header, { Title } from '~co/common/header'
import Alert from '~co/common/alert'

export default function PageAccountTfaLogin() {
    const { token } = useParams()
    const [code, setCode] = useState('')
    const [valid, setValid] = useState(false)
    const [search] = useSearchParams()
    const redirect = sessionStorage.getItem('redirect') || ''

    const error = useMemo(()=>{
        const { error } = Object.fromEntries(new URLSearchParams(search))||{}
        return error
    }, [search])

    const onChangeCodeField = useCallback(e=>{
        const value = e.target.value
        setCode(value)
        setValid(value.trim().length >= 6)

        // Only auto-submit a complete 6-digit TOTP. Recovery codes contain
        // letters and dashes and must be submitted explicitly.
        if (/^\d{6}$/.test(value.trim()))
            e.target.closest('form').requestSubmit()
    }, [])

    return (<>
        <Helmet><title>{t.s('tfa')}</title></Helmet>

        <form method='POST' action={`${API_ENDPOINT_URL}auth/tfa/${token}`}>
            <Header data-no-shadow>
                <Title>{t.s('tfa')}</Title>
            </Header>

            <Layout>
                {error ? (
                    <Alert variant='danger'>{error}</Alert>
                ) : null}

                <Text
                    autoFocus
                    required
                    type='text'
                    inputMode='text'
                    autoComplete='one-time-code'
                    autoCapitalize='none'
                    spellCheck='false'
                    name='code'
                    aria-label={t.s('enterTotp') + ' / ' + t.s('recoveryCode')}
                    placeholder={`${t.s('enterTotp')} / ${t.s('recoveryCode')}`}
                    value={code}
                    onChange={onChangeCodeField} />

                <input type='hidden' name='redirect' value={redirect} />

                <Buttons>
                    <Button
                        as='input' 
                        type='submit'
                        variant='primary'
                        value={t.s('signIn')}
                        disabled={!valid} />

                    <Button
                        as={Link}
                        variant='outline'
                        to='/account/login'>
                        {t.s('cancel')}
                    </Button>
                </Buttons>

                <Separator />

                <Buttons variant='between'>
                    <Button 
                        as={Link}
                        variant='link'
                        to={`/account/tfa/revoke/${token}`}>
                        {t.s('disable')}
                    </Button>

                    <Button 
                        href={links.help.tfa} 
                        variant='link'
                        target='_blank'>
                        {t.s('help')}
                    </Button>
                </Buttons>
            </Layout>
        </form>
    </>)
}
