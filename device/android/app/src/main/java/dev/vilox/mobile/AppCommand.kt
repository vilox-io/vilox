package dev.vilox.mobile

import android.app.UiAutomation
import android.content.Intent
import android.os.ParcelFileDescriptor
import android.util.Base64
import java.io.ByteArrayOutputStream
import java.io.InputStream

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
        return ParcelFileDescriptor.AutoCloseInputStream(ui.executeShellCommand(
            (listOf("/system/bin/sh", path, sequence, mode) + encoded).joinToString(" ")))
    }
    fun finish(stream: InputStream, sequence: String, mode: String): AppCommandResult = stream.use { input ->
        val bytes = ByteArrayOutputStream()
        val buffer = ByteArray(4096)
        while (true) {
            val count = input.read(buffer)
            if (count < 0) break
            check(bytes.size() + count <= 65536) { "App command output exceeds budget" }
            bytes.write(buffer, 0, count)
        }
        val output = bytes.toString(Charsets.UTF_8.name())
        check(output.endsWith('\n')) { "APP_COMMAND_COMPLETION_UNCONFIRMED" }
        val end = output.lastIndexOf('\n', output.length - 2)
        check(end >= 0) { "APP_COMMAND_COMPLETION_UNCONFIRMED" }
        val marker = output.substring(end + 1, output.length - 1)
        val prefix = "__VILOX_APP_RESULT__$sequence:$mode:"
        check(marker.startsWith(prefix)) { "APP_COMMAND_COMPLETION_UNCONFIRMED" }
        val code = marker.removePrefix(prefix).toIntOrNull()
        check(code != null && code in 0..255) { "APP_COMMAND_COMPLETION_UNCONFIRMED" }
        AppCommandResult(code, output.substring(0, end))
    }
}
