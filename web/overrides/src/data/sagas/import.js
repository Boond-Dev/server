import { call, put, select, takeLatest, takeLeading } from 'redux-saga/effects'
import Api from '../modules/api'
import * as c from '../constants/import'
import { loadCollections } from './collections/items'

// Keep the original File out of persisted Redux state. Retrying the same
// request uses the preview's receipt ID, even if the first response was lost.
let preview

export default function* () {
    yield takeLatest(c.IMPORT_FILE_UPLOAD_REQ, fileUpload)
    yield takeLeading(c.IMPORT_PARCEL_SAVE_REQ, parcelSave)
    yield takeLatest([c.IMPORT_CANCEL, 'RESET'], function* () { preview = undefined })
}

function* fileUpload({ file, ignore=false, onSuccess, onFail }) {
    if (ignore) return
    preview = undefined
    try {
        const { items=[], count, importId } = yield call(Api.upload, 'import/file', { import: file }, { timeout: 0 }, 3)
        if (!importId) throw new Error('Update the Boond server to enable safe imports.')
        preview = { import: file, importId }
        yield put({ type: c.IMPORT_FILE_UPLOAD_SUCCESS, items, count, onSuccess, onFail })
    } catch (error) {
        yield put({ type: c.IMPORT_FILE_UPLOAD_ERROR, error, onSuccess, onFail })
    }
}

function* parcelSave({ ignore=false, onSuccess, onFail }) {
    if (ignore) return
    try {
        const { mode, file } = yield select(state => state.import)
        if (!preview) throw new Error('Select the file again to import it.')
        const current = preview
        yield call(Api.upload, 'import/commit', { ...current, mode }, { timeout: 0 }, 3)
        if (preview !== current) return
        preview = undefined
        yield put({ type: c.IMPORT_PARCEL_SAVE_PROGRESS, ...file.count })
        yield loadCollections({})
        yield put({ type: c.IMPORT_PARCEL_SAVE_SUCCESS, onSuccess, onFail })
    } catch (error) {
        yield put({ type: c.IMPORT_PARCEL_SAVE_ERROR, error, onSuccess, onFail })
    }
}
