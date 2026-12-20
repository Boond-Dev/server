import React, { useCallback, useEffect, useState } from 'react'
import t from '~t'
import Api from '~data/modules/api'

import { Label, Text, Checkbox } from '~co/common/form'
import Alert from '~co/common/alert'
import Button from '~co/common/button'

const fields = [
    ['endpoint', 'Endpoint', 'https://s3.eu-central-1.amazonaws.com'],
    ['region', 'Region', 'us-east-1'],
    ['bucket', 'Bucket', ''],
    ['prefix', 'Prefix', 'boond-backups'],
    ['accessKey', 'Access key', ''],
]

const empty = {
    endpoint: '', region: 'us-east-1', bucket: '', prefix: 'boond-backups',
    accessKey: '', secretKey: '', pathStyle: false, sse: '', enabled: true,
    hasSecret: false, configured: false,
}

export default function SettingsBackupsS3() {
    const [data, setData] = useState(empty)
    const [loadError, setLoadError] = useState('')
    const [loading, setLoading] = useState(true)
    const [dirty, setDirty] = useState(false)
    const [busy, setBusy] = useState(false)
    const [message, setMessage] = useState('')
    const [error, setError] = useState('')

    const load = useCallback(async () => {
        setLoading(true)
        setLoadError('')
        try {
            const res = await Api._get('user/backup_destination')
            if (typeof res?.destination?.configured !== 'boolean')
                throw new Error('Invalid S3 settings response')
            setData({ ...empty, ...res.destination })
        } catch (e) {
            setLoadError(e?.message || 'Could not load S3 settings')
        } finally {
            setLoading(false)
        }
    }, [])

    useEffect(() => { load() }, [load])

    const set = (key) => (e) => {
        const value = e?.target?.type === 'checkbox' ? e.target.checked : e.target.value
        setData(current => ({ ...current, [key]: value }))
        setDirty(true)
        setError('')
        setMessage('')
    }

    const save = async (testAfter=false) => {
        setBusy(true); setError(''); setMessage('')
        try {
            const res = await Api._put('user/backup_destination', {
                endpoint: data.endpoint.trim(),
                region: data.region.trim() || 'us-east-1',
                bucket: data.bucket.trim(),
                prefix: data.prefix.trim(),
                accessKey: data.accessKey.trim(),
                secretKey: data.secretKey,
                pathStyle: !!data.pathStyle,
                sse: data.sse.trim(),
                enabled: !!data.enabled,
            })
            setData(current => ({ ...current, ...(res.destination || {}), secretKey: '' }))
            setDirty(false)
            if (testAfter)
                await test()
            else
                setMessage('Saved')
        } catch (e) {
            setError(e.message || 'Could not save S3 settings')
        } finally {
            setBusy(false)
        }
    }

    const test = async () => {
        setBusy(true); setError(''); setMessage('')
        try {
            await Api._post('user/backup_destination/test', {})
            setMessage('S3 connection works')
            await load()
        } catch (e) {
            setError(e.message || 'S3 connection failed')
            await load()
        } finally {
            setBusy(false)
        }
    }

    const remove = async () => {
        if (!confirm('Remove the personal S3 backup destination?'))
            return
        setBusy(true); setError(''); setMessage('')
        try {
            await Api._del('user/backup_destination')
            setData({ ...empty })
            setDirty(false)
            setMessage('Personal S3 destination removed')
        } catch (e) {
            setError(e.message || 'Could not remove S3 settings')
        } finally {
            setBusy(false)
        }
    }

    if (loading)
        return <Alert>{t.s('loading') || 'Loading…'}</Alert>

    if (loadError)
        return (
            <div style={{gridColumn: '1/-1'}}>
                <Label>Personal S3 backup</Label>
                <Alert variant='warning'>{loadError}</Alert>
                <Button as='button' type='button' onClick={load}>Retry</Button>
            </div>
        )

    return (
        <div style={{gridColumn: '1/-1'}}>
            <Label>Personal S3 backup</Label>
            <Alert>
                Optional per-user S3-compatible storage. When enabled, this account's
                backups go to this destination; otherwise the server's operator S3
                configuration is used. Credentials are encrypted at rest.
            </Alert>

            {fields.map(([key, label, placeholder]) => (
                <React.Fragment key={key}>
                    <Label id={'backup-s3-' + key}>{label}</Label>
                    <Text
                        aria-labelledby={'backup-s3-' + key}
                        value={data[key] || ''}
                        placeholder={placeholder}
                        autoComplete='off'
                        disabled={busy}
                        onChange={set(key)} />
                </React.Fragment>
            ))}

            <Label id='backup-s3-secretKey'>Secret key</Label>
            <Text
                aria-labelledby='backup-s3-secretKey'
                value={data.secretKey || ''}
                placeholder={data.hasSecret ? 'Stored — leave blank to keep' : ''}
                autoComplete='new-password'
                disabled={busy}
                type='password'
                onChange={set('secretKey')} />

            <Label id='backup-s3-sse'>Server-side encryption</Label>
            <Text aria-labelledby='backup-s3-sse' value={data.sse || ''} placeholder='AES256 (optional)' disabled={busy} onChange={set('sse')} />

            <Checkbox checked={!!data.pathStyle} disabled={busy} onChange={set('pathStyle')}>
                Path-style bucket addressing (MinIO, R2, B2)
            </Checkbox>
            <Checkbox checked={!!data.enabled} disabled={busy} onChange={set('enabled')}>
                Use this destination for new backups
            </Checkbox>

            <div style={{display: 'flex', gap: 8, flexWrap: 'wrap', marginTop: 10}}>
                <Button variant='primary' disabled={busy} onClick={()=>save(false)}>Save</Button>
                <Button disabled={busy} onClick={()=>save(true)}>Save & test</Button>
                <Button as='button' type='button' disabled={busy || dirty || !data.configured} onClick={test}>Test</Button>
                <Button accent='danger' disabled={busy || !data.configured} onClick={remove}>Remove</Button>
            </div>

            {dirty && <Alert>Choose Save & test to check your changes.</Alert>}
            {/* The server updates both timestamps together on a test, but only updated on a save. */}
            {!dirty && data.lastTestAt && data.lastTestAt === data.updated && (
                <div style={{marginTop: 8, opacity: 0.8}}>
                    Last test: {data.lastTestOk ? 'ok' : 'failed'}
                    {data.lastTestError ? ` — ${data.lastTestError}` : ''}
                </div>
            )}
            {message && <Alert variant='success'>{message}</Alert>}
            {error && <Alert variant='warning'>{error}</Alert>}
        </div>
    )
}


