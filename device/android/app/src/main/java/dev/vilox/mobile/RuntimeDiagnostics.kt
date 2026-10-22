package dev.vilox.mobile

import android.content.Context
import org.json.JSONObject
import java.io.File
import java.io.FileOutputStream

/** Public phases only; Connection settings, exception messages and user content never enter diagnostics. */
object RuntimeDiagnostics {
    private var phase = "not_started"
    @Synchronized fun record(context: Context, stage: String, bootstrapHash: String, failure: Exception? = null) {
        phase = stage
        val value = JSONObject().put("phase", stage).put("sourceHash", NativeIdentity.sourceHash)
            .put("bootstrapHash", bootstrapHash).put("pid", android.os.Process.myPid())
            .put("errorClass", failure?.javaClass?.simpleName ?: "")
        try {
            val pending = File(context.filesDir, "native-diagnostic.pending")
            FileOutputStream(pending).use { it.write(value.toString().toByteArray()); it.fd.sync() }
            check(pending.renameTo(File(context.filesDir, "native-diagnostic.json")))
        } catch (_: Exception) { /* Diagnostic failure cannot create input readiness. */ }
    }
    @Synchronized fun failed(context: Context, bootstrapHash: String, error: Exception) = record(context, phase, bootstrapHash, error)
    fun read(context: Context): JSONObject {
        val file = File(context.filesDir, "native-diagnostic.json")
        return if (file.isFile && file.length() < 8192) JSONObject(file.readText()) else JSONObject().put("phase", "unavailable")
    }
}
