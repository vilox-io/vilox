package dev.vilox.mobile

import android.content.ContentProvider
import android.content.ContentValues
import android.database.Cursor
import android.database.MatrixCursor
import android.net.Uri
import android.os.Binder
import android.os.Handler
import android.os.Looper
import android.os.ParcelFileDescriptor
import java.io.File
import java.io.FileOutputStream
import java.util.UUID

/** Manifest DUMP permission plus a shell/root/self UID is required for every operation. */
class BootstrapProvider : ContentProvider() {
    override fun onCreate() = true
    private fun authorized() {
        check(Binder.getCallingUid() in setOf(2000, 0, android.os.Process.myUid())) { "debug channel required" }
    }
    private fun syncDirectory(directory: File) {
        val fd = android.system.Os.open(directory.path, android.system.OsConstants.O_RDONLY, 0)
        try { android.system.Os.fsync(fd) } finally { android.system.Os.close(fd) }
    }
    override fun openFile(uri: Uri, mode: String): ParcelFileDescriptor {
        authorized()
        require(mode == "w" && uri.path == "/config")
        val ctx = requireNotNull(context)
        val pending = File(ctx.filesDir, "bootstrap-" + UUID.randomUUID() + ".pending")
        return ParcelFileDescriptor.open(pending,
            ParcelFileDescriptor.MODE_CREATE or ParcelFileDescriptor.MODE_TRUNCATE or ParcelFileDescriptor.MODE_WRITE_ONLY,
            Handler(Looper.getMainLooper())) { error ->
            try {
                if (error != null) return@open
                require(pending.length() in 1..65536) { "bootstrap configuration budget" }
                BootstrapConfig.parse(org.json.JSONObject(pending.readText()))
                FileOutputStream(pending, true).use { it.fd.sync() }
                check(pending.renameTo(File(ctx.filesDir, "bootstrap.json")))
                syncDirectory(ctx.filesDir)
            } catch (_: Exception) {
                // A rejected write does not publish a new bootstrap. The caller reads the actual published configuration.
            } finally { pending.delete() }
        }.also {
            pending.setReadable(false, false); pending.setWritable(false, false)
            check(pending.setReadable(true, true) && pending.setWritable(true, true))
        }
    }
    override fun query(uri: Uri, projection: Array<out String>?, selection: String?,
                       selectionArgs: Array<out String>?, sortOrder: String?): Cursor {
        authorized()
        val ctx = requireNotNull(context)
        if (uri.path == "/diagnostics") {
            val fields = arrayOf("phase", "preparationId", "errorClass", "pid", "listenPort")
            val file = File(ctx.filesDir, "native-diagnostic.json")
            return MatrixCursor(fields).apply {
                if (file.isFile) {
                    val diagnostic = org.json.JSONObject(file.readText())
                    addRow(fields.map { diagnostic.optString(it) }.toTypedArray())
                }
            }
        }
        if (uri.path == "/configuration") {
            val fields = arrayOf("deviceId", "preparationId", "allowedApps", "listenHost", "port", "commandScript")
            val file = File(ctx.filesDir, "bootstrap.json")
            return MatrixCursor(fields).apply {
                if (file.isFile) {
                    val config = BootstrapConfig.parse(org.json.JSONObject(file.readText())).json()
                    addRow(fields.map { config.get(it).toString() }.toTypedArray())
                }
            }
        }
        throw IllegalArgumentException("unknown native bootstrap path")
    }
    override fun getType(uri: Uri) = "application/json"
    override fun insert(uri: Uri, values: ContentValues?): Uri? = throw UnsupportedOperationException()
    override fun update(uri: Uri, values: ContentValues?, selection: String?, selectionArgs: Array<out String>?): Int = throw UnsupportedOperationException()
    override fun delete(uri: Uri, selection: String?, selectionArgs: Array<out String>?): Int = throw UnsupportedOperationException()
}
