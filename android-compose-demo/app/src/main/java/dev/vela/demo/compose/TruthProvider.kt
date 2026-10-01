package dev.vela.demo.compose

import android.content.ContentProvider
import android.content.ContentValues
import android.database.Cursor
import android.database.MatrixCursor
import android.net.Uri
import android.os.Bundle

/** Read-only shell diagnostic endpoint. Android enforces DUMP before query reaches this provider. */
class TruthProvider : ContentProvider() {
    override fun onCreate(): Boolean = true

    override fun query(
        uri: Uri,
        projection: Array<out String>?,
        selection: String?,
        selectionArgs: Array<out String>?,
        sortOrder: String?,
    ): Cursor {
        require(uri.authority == AUTHORITY && uri.path == STATE_PATH) {
            "Only content://$AUTHORITY$STATE_PATH is exposed"
        }
        require(projection == null || projection.contentEquals(arrayOf(JSON_COLUMN))) {
            "Only the json column is exposed"
        }
        require(selection == null && selectionArgs == null && sortOrder == null) {
            "The truth endpoint does not accept query commands or filters"
        }
        return MatrixCursor(arrayOf(JSON_COLUMN), 1).apply {
            addRow(arrayOf(TruthSnapshotStore.read()))
        }
    }

    override fun getType(uri: Uri): String {
        require(uri.authority == AUTHORITY && uri.path == STATE_PATH) {
            "Only content://$AUTHORITY$STATE_PATH is exposed"
        }
        return "application/json"
    }

    override fun insert(uri: Uri, values: ContentValues?): Uri = readOnlyFailure()

    override fun update(uri: Uri, values: ContentValues?, selection: String?, selectionArgs: Array<out String>?): Int =
        readOnlyFailure()

    override fun delete(uri: Uri, selection: String?, selectionArgs: Array<out String>?): Int = readOnlyFailure()

    override fun call(method: String, arg: String?, extras: Bundle?): Bundle = readOnlyFailure()

    private fun <T> readOnlyFailure(): T = throw UnsupportedOperationException("Truth provider is read-only")

    companion object {
        private const val AUTHORITY = "dev.vela.demo.compose.truth"
        private const val STATE_PATH = "/state"
        private const val JSON_COLUMN = "json"
    }
}
