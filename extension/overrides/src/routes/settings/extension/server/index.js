import React, { useState, useCallback } from 'react'
import t from '~t'
import browser from '~target/extension/browser'

import { Title, Label, SubLabel, Text, Separator } from '~co/common/form'
import Button from '~co/common/button'
import { Error as showError } from '~co/overlay/dialog'
import { normalizeServerURL, checkServer } from '~assets/target/extension/welcome/server'

export default function SettingsExtensionServer() {
    const current = (typeof localStorage !== 'undefined' && localStorage.getItem('boond_server_url')) || ''
    const [value, setValue] = useState(current || 'https://')
    const [saving, setSaving] = useState(false)

    const save = useCallback(async ()=>{
        if (saving)
            return
        setSaving(true)
        try {
            const origin = normalizeServerURL(value)
            const host = new URL(origin).hostname
            const granted = await browser.permissions.request({ origins: [`*://${host}/*`] })
            if (!granted)
                throw new Error('Allow access to this server to continue')

            await checkServer(origin)
            await browser.storage.local.set({ boond_server_url: origin })
            localStorage.setItem('boond_server_url', origin)
            window.location.reload()
        } catch (e) {
            showError(e)
            setSaving(false)
        }
    }, [value, saving])

    return (
        <>
            <Title>Server</Title>
            <Label id="server-label">Boond API URL</Label>
            <Text
                aria-labelledby='server-label'
                type='url'
                value={value}
                disabled={saving}
                autoComplete='url'
                spellCheck='false'
                placeholder='https://api.example.com'
                onChange={e=>setValue(e.target.value)} />
            <SubLabel>
                {current ? `Currently connected to ${current}` : 'No server configured yet.'}
                {' '}The API origin, not the web app origin. Changing it reloads the extension.
            </SubLabel>
            <div style={{marginTop: 10}}>
                <Button
                    variant='primary'
                    disabled={saving}
                    onClick={save}>
                    {saving ? 'Saving…' : 'Save and reconnect'}
                </Button>
            </div>
            <Separator />
        </>
    )
}

