import React, { useState } from 'react'
import { useDispatch } from 'react-redux'
import { API_ENDPOINT_URL } from '~data/constants/app'
import Api from '~data/modules/api'
import { load } from '~data/actions/backups'

import { Item, ItemTitle } from '~co/common/list'
import { LongDateTime } from '~modules/format/date'
import Button from '~co/common/button'

export default function SettingsBackupsFilesItem({ _id, created, status, error, destination, remoteError, remoteUnknown, deletePending }) {
    const dispatch = useDispatch()
    const [busy, setBusy] = useState(false)
    const [failure, setFailure] = useState('')
    const ready = status === 'ready' && !deletePending
    const uploading = remoteError === 'S3 upload pending'
    const remote = destination && destination !== 'local' && !remoteError
    const state = deletePending ? 'Deletion pending'
        : status === 'failed' ? 'Backup failed'
        : !ready ? 'Preparing backup…'
        : uploading ? 'Ready locally. Uploading to S3…'
        : remote ? 'Ready locally and on S3' : 'Ready locally'

    const changeRemote = async () => {
        if (busy || (remote && !confirm('Remove this backup from S3?')))
            return
        setBusy(true)
        setFailure('')
        try {
            if (remote)
                await Api._del('backup/' + _id + '/s3')
            else
                await Api._post('backup/' + _id + '/s3', {})
        } catch (err) {
            setFailure((remote ? 'S3 removal failed. ' : 'S3 upload failed. ') +
                (err?.message || 'Check your destination and retry.'))
        } finally {
            setBusy(false)
            dispatch(load())
        }
    }

    return (
        <Item style={{ height: 'auto', flexWrap: 'wrap', whiteSpace: 'normal', paddingBlock: 8, gap: 6 }}>
            <ItemTitle><LongDateTime date={created}/></ItemTitle>
            <span role='status'>{state}</span>
            {(failure || error || (!uploading && remoteError)) && (
                <div role='alert' style={{ width: '100%', overflowWrap: 'anywhere' }}>
                    {failure || error || remoteError}
                </div>
            )}
            {ready ? <>
                {['zip', 'html', 'csv'].map(format=>(
                    <Button key={format} href={API_ENDPOINT_URL + 'backup/' + _id + '.' + format}
                        variant={format === 'zip' ? 'primary' : 'default'} download>
                        {format.toUpperCase()}
                    </Button>
                ))}
                {remoteUnknown || uploading ? (
                    <Button as='button' type='button' onClick={()=>dispatch(load())}>Refresh</Button>
                ) : <Button as='button' type='button' disabled={busy} onClick={changeRemote}>
                    {busy ? 'Working…' : remote ? 'Remove S3' : remoteError ? 'Retry S3 upload' : 'Upload S3'}
                </Button>}
            </> : (
                <Button as='button' type='button' onClick={()=>dispatch(load())}>Refresh</Button>
            )}
        </Item>
    )
}
