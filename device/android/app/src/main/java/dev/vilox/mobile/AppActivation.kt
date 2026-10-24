package dev.vilox.mobile

import android.app.UiAutomation
import android.content.Intent
import android.os.ParcelFileDescriptor
import java.io.ByteArrayOutputStream

/** Resume the selected task through the instrumentation's platform authority. */
internal fun activateApp(ui: UiAutomation, intent: Intent, userId: Int) {
    require(userId >= 0) { "explicit Android user required" }
    val component = requireNotNull(intent.component) { "explicit App component required" }
    val args = mutableListOf(
        "am", "start", "-W", "--user", userId.toString(),
        "-n", component.flattenToString(), "-f", intent.flags.toString()
    )
    intent.action?.let { args.addAll(listOf("-a", it)) }
    intent.categories?.sorted()?.forEach { args.addAll(listOf("-c", it)) }
    // UiAutomation uses Runtime.exec(String), not a shell; quotes would be literal.
    require(args.all { arg -> arg.isNotEmpty() && arg.none { it.isWhitespace() || it == '\u0000' } })
    val command = args.joinToString(" ")
    val output = ParcelFileDescriptor.AutoCloseInputStream(ui.executeShellCommand(command)).use { input ->
        val bytes = ByteArrayOutputStream()
        val buffer = ByteArray(4096)
        while (true) {
            val count = input.read(buffer)
            if (count < 0) break
            check(bytes.size() + count <= 65536) { "App activation output exceeds budget" }
            bytes.write(buffer, 0, count)
        }
        bytes.toString(Charsets.UTF_8.name())
    }
    check(output.lineSequence().any { it.trim() == "Status: ok" }) {
        "APP_ACTIVATION_TOOL_RESULT_UNCONFIRMED"
    }
}
