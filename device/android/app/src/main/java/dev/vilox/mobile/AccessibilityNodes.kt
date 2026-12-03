package dev.vilox.mobile

import android.app.UiAutomation
import android.os.Build
import android.view.accessibility.AccessibilityNodeInfo
import android.view.accessibility.AccessibilityWindowInfo

/** Root of the top application window, read from the current window list. */
@Suppress("DEPRECATION")
internal inline fun <T> UiAutomation.withApplicationRoot(read: (AccessibilityNodeInfo?) -> T): T {
    val windows = windows
    var root: AccessibilityNodeInfo? = null
    try {
        val window = windows.filter { it.type == AccessibilityWindowInfo.TYPE_APPLICATION }.maxByOrNull { it.layer }
        root = window?.let {
            if (Build.VERSION.SDK_INT >= 33)
                it.getRoot(AccessibilityNodeInfo.FLAG_PREFETCH_DESCENDANTS_DEPTH_FIRST or
                    AccessibilityNodeInfo.FLAG_PREFETCH_UNINTERRUPTIBLE)
            else it.root
        }
        return read(root)
    } finally {
        root?.recycle()
        windows.forEach { it.recycle() }
    }
}
