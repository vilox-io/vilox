package dev.vilox.mobile

import android.app.UiAutomation
import android.view.accessibility.AccessibilityNodeInfo

/** The root returned by UiAutomation is owned by this one synchronous read. */
@Suppress("DEPRECATION")
internal inline fun <T> UiAutomation.withActiveAccessibilityRoot(read: (AccessibilityNodeInfo?) -> T): T {
    val root = rootInActiveWindow
    return try { read(root) } finally { root?.recycle() }
}
