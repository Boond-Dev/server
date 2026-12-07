import React from 'react'
import t from '~t'

import Alert from '~co/common/alert'

export default function SettingsBackupsAutomatic() {
    return (
        <Alert style={{gridColumn: '1/-1'}}>
            {t.s('backupsD')}
        </Alert>
    )
}
