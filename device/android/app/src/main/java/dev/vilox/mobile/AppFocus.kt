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
    private const val packageName = "[A-Za-z][A-Za-z0-9_]*(?:\\.[A-Za-z0-9_]+)+"
    private val window = Regex("Window\\{([0-9a-f]+) u(\\d+) [^}]+\\}")
    private val windowHeader = Regex("^\\s*Window #\\d+ (Window\\{[0-9a-f]+ u\\d+ [^}]+\\}):$")
    private val activity = Regex("ActivityRecord\\{([0-9a-f]+) u(\\d+) ($packageName)/[^\\s}]+")
    private val owner = Regex("^\\s*mOwnerUid=(\\d+)\\b.*\\bpackage=($packageName)(?:\\s.*)?$")
    private val windowDisplay = Regex("^\\s*mDisplayId=(\\d+)(?:\\s+.*)?$")
    private data class Window(val token: String, val user: Int)
    private data class Activity(val token: String, val user: Int, val app: String)
    private fun window(value: String): Window? = window.matchEntire(value)?.let {
        Window(it.groupValues[1], it.groupValues[2].toInt())
    }
    private fun activity(value: String): Activity? = activity.find(value)?.let {
        Activity(it.groupValues[1], it.groupValues[2].toInt(), it.groupValues[3])
    }
    fun app(text: String, userId: Int, displayId: Int, perDisplay: Boolean): String? {
        var currentDisplay: Int? = if (perDisplay) null else 0
        val windows = mutableListOf<Window>()
        val activities = mutableListOf<Activity>()
        val lines = text.lines()
        for (line in lines) {
            if (perDisplay && line.startsWith("WINDOW MANAGER")) currentDisplay = null
            if (perDisplay && line.trimStart().startsWith("Display:")) {
                currentDisplay = display.matchEntire(line)?.groupValues?.get(1)?.toIntOrNull()
                continue
            }
            if (currentDisplay != displayId) continue
            val value = line.trim()
            when {
                value.startsWith("mCurrentFocus=") -> windows.add(window(value.substringAfter('=')) ?: return null)
                value.startsWith("mFocusedApp=") -> activities.add(activity(value.substringAfter('=')) ?: return null)
            }
        }
        if (windows.size != 1 || activities.size != 1) return null
        val focused = windows.single()
        val app = activities.single()
        if (focused.user != userId || app.user != userId) return null

        val headers = lines.mapIndexedNotNull { index, line ->
            windowHeader.matchEntire(line)?.let { index to window(it.groupValues[1])!! }
        }
        val header = headers.singleOrNull { it.second == focused } ?: return null
        val indent = lines[header.first].length - lines[header.first].trimStart().length
        val end = (header.first + 1 until lines.size).firstOrNull {
            lines[it].isNotBlank() && lines[it].length - lines[it].trimStart().length <= indent
        } ?: lines.size
        val details = lines.subList(header.first + 1, end)
        val displays = details.mapNotNull { windowDisplay.matchEntire(it)?.groupValues?.get(1)?.toIntOrNull() }
        val owners = details.mapNotNull { owner.matchEntire(it) }
        // PopupWindow titles are arbitrary. Resolve the actual focused WindowState
        // to its owning package and ActivityRecord in this one WindowManager dump.
        val attachedActivities = details.filter {
            it.trimStart().startsWith("mActivityRecord=") || it.trimStart().startsWith("mAppToken=") || "mToken=" in it
        }.mapNotNull { activity(it) }.distinct()
        if (displays != listOf(displayId) || owners.size != 1 || attachedActivities != listOf(app)) return null
        val windowOwner = owners.single()
        if (windowOwner.groupValues[1].toInt() / 100000 != userId || windowOwner.groupValues[2] != app.app) return null
        return app.app
    }
}

internal class AppFocus(private val ui: UiAutomation, private val userId: Int, private val displayId: Int, private val sdk: Int) {
    fun current(check: () -> Unit): String? {
        check()
        val bytes = ByteArrayOutputStream()
        // WindowState emits its ActivityRecord/token only in the full dump.
        // The parser needs that ownership link, including for arbitrary popup titles.
        ParcelFileDescriptor.AutoCloseInputStream(ui.executeShellCommand("dumpsys -t 1 window -a")).use { input ->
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
