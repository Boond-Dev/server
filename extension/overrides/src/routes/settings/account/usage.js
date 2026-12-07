import React from 'react'
import t from '~t'
import { connect } from 'react-redux'
import { user } from '~data/selectors/user'
import { collection } from '~data/selectors/collections'
import { refresh as userRefresh } from '~data/actions/user'
import { load as collectionsLoad } from '~data/actions/collections'

import { Label, Progress } from '~co/common/form'
import { LongDate } from '~modules/format/date'

class SettingsAccountUsage extends React.Component {
    componentDidMount() {
        this.props.userRefresh()
        this.props.collectionsLoad()
    }

    render() {
        const { user: { _id, registered, files }, allBookmarksCollection } = this.props

        return (
            <>
                {/* Type */}
                <Label>{t.s('accountType')}</Label>
                <div>{t.s('free')}</div>
    
                {/* Space */}
                <Label>{t.s('usedSpace')}</Label>
                <Progress
                    display='file_size'
                    min='0'
                    max={files.size}
                    value={files.used}>
                    {t.s('usedForUploads')}

                </Progress>
    
                <div />
                <Progress
                    display='infinite'
                    value={allBookmarksCollection.count}>
                    {t.s('bookmarks')}
                </Progress>
    
                {/* User */}
                <Label>User ID</Label>
                <div>{_id}</div>
    
                <Label>{t.s('registered')}</Label>
                <LongDate date={registered} />
            </>
        )
    }
}

export default connect(
	(state)=>({
        user: user(state),
        allBookmarksCollection: collection(state, 0)
    }),
    { userRefresh, collectionsLoad }
)(SettingsAccountUsage)