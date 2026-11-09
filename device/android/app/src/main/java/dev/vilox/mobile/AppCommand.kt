package dev.vilox.mobile

import android.app.UiAutomation
import android.content.Intent
import android.os.Build
import android.os.ParcelFileDescriptor
import android.util.Base64
import java.io.ByteArrayOutputStream
import java.io.InputStream
import java.util.UUID
import org.json.JSONObject

internal class AppCommandCompletionUnavailable(diagnostic: String, cause: Exception? = null) :
    IllegalStateException("APP_COMMAND_COMPLETION_UNCONFIRMED: $diagnostic", cause)

/** Keeps draining after the diagnostic budget so stderr cannot block the command. */
private class AppCommandCapture(private val limit: Int) {
    private val bytes = ByteArrayOutputStream()
    var truncated = false
        private set
    @Synchronized fun append(buffer: ByteArray, count: Int) {
        val kept = minOf(count, limit - bytes.size())
        bytes.write(buffer, 0, kept)
        if (kept < count) truncated = true
    }
    @Synchronized fun text(): String = bytes.toString(Charsets.UTF_8.name())
    fun diagnostic(): String = JSONObject.quote(text()) + if (truncated) " (truncated)" else ""
}

private class AppCommandStream(private val output: InputStream, private val error: InputStream?) : InputStream() {
    private val stderr = AppCommandCapture(4096)
    @Volatile private var stderrFailure: Exception? = null
    private val reader = error?.let { input -> Thread({
        try {
            input.use {
                val buffer = ByteArray(4096)
                while (true) {
                    val count = it.read(buffer)
                    if (count < 0) break
                    stderr.append(buffer, count)
                }
            }
        } catch (failure: Exception) { stderrFailure = failure }
    }, "Vilox App command stderr").apply { start() } }

    override fun read(): Int = output.read()
    override fun read(buffer: ByteArray, offset: Int, length: Int): Int = output.read(buffer, offset, length)
    fun finishErrors() { reader?.join() }
    fun diagnostic(): String = "stderr=" + if (error == null) "unavailable (SDK < 31)" else
        stderr.diagnostic() + (stderrFailure?.let { "; stderrReadFailure=${it.javaClass.simpleName}" } ?: "")
    fun attachFailure(failure: Exception) { stderrFailure?.let { failure.addSuppressed(it) } }
    override fun close() {
        var failure: Exception? = null
        for (close in listOf<() -> Unit>({ output.close() }, { error?.close() }, { reader?.join() })) {
            try { close() } catch (error: Exception) {
                if (failure == null) failure = error else failure.addSuppressed(error)
            }
        }
        failure?.let { throw it }
    }
}

internal data class AppCommandResult(val exitCode: Int, val output: String) {
    val launched: Boolean get() = exitCode == 0 && output.lineSequence().any { it.trim() == "Status: ok" }
}

/** Official ActivityManager argv; the prepared script reports its actual exit. */
internal class AppCommand(private val ui: UiAutomation, private val path: String, private val userId: Int) {
    init {
        require(Regex("/data/local/tmp/vilox-app-command-[A-Za-z0-9_-]+\\.sh").matches(path) && userId >= 0)
    }
    fun launchArguments(intent: Intent, extras: Map<String, String> = emptyMap()): List<String> {
        val component = requireNotNull(intent.component) { "explicit App component required" }
        val args = mutableListOf("am", "start", "-W", "--user", userId.toString(),
            "-n", component.flattenToString(), "-f", intent.flags.toString())
        intent.action?.let { args.addAll(listOf("-a", it)) }
        intent.categories?.sorted()?.forEach { args.addAll(listOf("-c", it)) }
        extras.toSortedMap().forEach { (key, value) -> args.addAll(listOf("--es", key, value)) }
        require(args.none { it.contains('\u0000') }) { "App argument contains NUL" }
        return args
    }
    fun terminationArguments(app: String): List<String> {
        require(Regex("[A-Za-z][A-Za-z0-9_]*(\\.[A-Za-z0-9_]+)+").matches(app))
        return listOf("am", "force-stop", "--user", userId.toString(), app)
    }
    // Opening the stream submits the process. Callers guard only this handoff;
    // draining the original result does not hold the Stop/fence lock.
    fun start(sequence: String, mode: String, args: List<String>): InputStream {
        require(Regex("[1-9][0-9]{0,18}").matches(sequence) && mode in listOf("launch", "resume", "terminate"))
        require(args.size >= 2 && args[0] == "am" && args[1] == if(mode == "terminate") "force-stop" else "start")
        val encoded = args.map { "x" + Base64.encodeToString(it.toByteArray(Charsets.UTF_8), Base64.NO_WRAP) }
        val command = (listOf("/system/bin/sh", path, sequence, mode) + encoded).joinToString(" ")
        return open(command)
    }

    /** Qualification uses the original SDK Binder, without issuing an App input. */
    fun verifySdk() {
        val nonce = (UUID.randomUUID().mostSignificantBits ushr 1).coerceAtLeast(1).toString()
        val result = finish(open("/system/bin/printf \\n__VILOX_APP_RESULT__$nonce:probe:0\\n"), nonce, "probe")
        check(result.exitCode == 0 && result.output.isEmpty()) { "ANDROID_SDK_CHANNEL_UNAVAILABLE" }
    }

    private fun open(command: String): InputStream {
        if (Build.VERSION.SDK_INT >= 31) {
            val pipes = ui.executeShellCommandRwe(command)
            // This command has no stdin. Close the SDK's write descriptor so its
            // own forwarding thread can retire after the original command.
            try { pipes[1].close() } catch (error: Exception) {
                for (pipe in listOf(pipes[0], pipes[2])) {
                    try { pipe.close() } catch (closeError: Exception) { error.addSuppressed(closeError) }
                }
                throw error
            }
            return AppCommandStream(ParcelFileDescriptor.AutoCloseInputStream(pipes[0]),
                ParcelFileDescriptor.AutoCloseInputStream(pipes[2]))
        }
        return AppCommandStream(ParcelFileDescriptor.AutoCloseInputStream(ui.executeShellCommand(command)), null)
    }
    fun finish(stream: InputStream, sequence: String, mode: String): AppCommandResult = stream.use { input ->
        val bytes = AppCommandCapture(65536)
        val buffer = ByteArray(4096)
        try {
            while (true) {
                val count = input.read(buffer)
                if (count < 0) break
                bytes.append(buffer, count)
            }
            (input as? AppCommandStream)?.finishErrors()
        } catch (error: Exception) {
            // Preserve the read failure while retiring both original pipes;
            // diagnostics must never replace it with a close/budget failure.
            try { input.close() } catch (closeError: Exception) { error.addSuppressed(closeError) }
            val failure = AppCommandCompletionUnavailable("stdout=${bytes.diagnostic()}; " +
                ((input as? AppCommandStream)?.diagnostic() ?: "stderr=unavailable"), error)
            (input as? AppCommandStream)?.attachFailure(failure)
            throw failure
        }
        val output = bytes.text()
        fun unconfirmed(): Nothing {
            val failure = AppCommandCompletionUnavailable("stdout=${bytes.diagnostic()}; " +
                ((input as? AppCommandStream)?.diagnostic() ?: "stderr=unavailable"))
            (input as? AppCommandStream)?.attachFailure(failure)
            throw failure
        }
        if (bytes.truncated || !output.endsWith('\n')) unconfirmed()
        val end = output.lastIndexOf('\n', output.length - 2)
        if (end < 0) unconfirmed()
        val marker = output.substring(end + 1, output.length - 1)
        val prefix = "__VILOX_APP_RESULT__$sequence:$mode:"
        if (!marker.startsWith(prefix)) unconfirmed()
        val code = marker.removePrefix(prefix).toIntOrNull()
        if (code == null || code !in 0..255) unconfirmed()
        AppCommandResult(code, output.substring(0, end))
    }
}
