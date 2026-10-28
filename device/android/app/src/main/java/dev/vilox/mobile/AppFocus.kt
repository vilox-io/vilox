package dev.vilox.mobile

import android.app.UiAutomation
import android.os.ParcelFileDescriptor
import java.io.ByteArrayOutputStream

/** WindowManager owns foreground identity; querying it never asks the App to
 * construct an accessibility subtree. The two dump layouts are Android's
 * pre-29 global focus and 29+ per-display focus, not Vilox protocol aliases. */
internal object WindowFocus {
    // DisplayContent appends window-organization and root-task diagnostics.
    // Only the complete numeric mDisplayId token identifies this section.
    private val display = Regex("^\\s*Display: mDisplayId=(\\d+)(?:\\s+.*)?$")
    private val identity = Regex("\\bu(\\d+)\\s+([A-Za-z][A-Za-z0-9_]*(?:\\.[A-Za-z0-9_]+)+)/[^\\s}]+")
    fun app(text: String, userId: Int, displayId: Int, perDisplay: Boolean): String? {
        var currentDisplay: Int? = if (perDisplay) null else 0
        val windows = mutableListOf<Pair<Int, String>>()
        val activities = mutableListOf<Pair<Int, String>>()
        for (line in text.lineSequence()) {
            if (line.trimStart().startsWith("Display:")) {
                currentDisplay = display.matchEntire(line)?.groupValues?.get(1)?.toIntOrNull()
                continue
            }
            if (currentDisplay != displayId) continue
            val value = line.trim()
            val destination = when {
                value.startsWith("mCurrentFocus=") -> windows
                value.startsWith("mFocusedApp=") -> activities
                else -> continue
            }
            val match = identity.find(value) ?: return null
            val user = match.groupValues[1].toIntOrNull() ?: return null
            destination.add(user to match.groupValues[2])
        }
        // No first/last match, no guessed package from window titles alone.
        // A system dialog or another user/display cannot stand in for the App.
        if (windows.size != 1 || activities.size != 1 || windows[0] != activities[0] || windows[0].first != userId) return null
        return windows[0].second
    }
}

internal class AppFocus(private val ui: UiAutomation, private val userId: Int, private val displayId: Int, private val sdk: Int) {
    fun current(check: () -> Unit): String? {
        check()
        val section = if (sdk >= 29) "displays" else "windows"
        val bytes = ByteArrayOutputStream()
        ParcelFileDescriptor.AutoCloseInputStream(ui.executeShellCommand("dumpsys -t 1 window $section")).use { input ->
            val buffer = ByteArray(8192)
            while (true) {
                check()
                val count = input.read(buffer)
                if (count < 0) break
                check(bytes.size() + count <= 1024 * 1024) { "WindowManager focus output exceeds read budget" }
                bytes.write(buffer, 0, count)
            }
        }
        check()
        // UiAutomation logs a dead shell Binder and returns an EOF pipe. An
        // empty dump is a failed read, not WindowManager reporting no focus.
        check(bytes.size() != 0) { "WINDOW_FOCUS_READ_EMPTY" }
        return WindowFocus.app(bytes.toString(Charsets.UTF_8.name()), userId, displayId, sdk >= 29)
    }
}
