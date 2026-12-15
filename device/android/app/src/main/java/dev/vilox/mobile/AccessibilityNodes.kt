package dev.vilox.mobile

import android.app.UiAutomation
import android.os.Build
import android.view.accessibility.AccessibilityNodeInfo
import android.view.accessibility.AccessibilityWindowInfo

/**
 * Root of the top in-scope window. The scope is the device-level system Apps
 * plus the currently selected business App; the top application window is
 * always a candidate, and system-owned popups may cover it. The executor
 * keeps no workspace authorization: the engine authorizes business Apps per
 * operation before dispatch.
 */
internal inline fun <T> UiAutomation.withObservationRoot(noinline inScope: (String) -> Boolean,
                                                         read: (AccessibilityNodeInfo?) -> T): T {
    val windows = windows
    var root: AccessibilityNodeInfo? = null
    try {
        root = selectObservationRoot(windows, inScope)
        return read(root)
    } finally {
        root?.recycle()
        windows.forEach { it.recycle() }
    }
}

/**
 * Pop-up windows can be owned by the system and still be the only visible
 * interaction surface. Only the OS permission/ANR packages authorized for
 * dialog recovery may replace the application as observation root. Input
 * method windows are outside the candidate types, so they never become the
 * observed App even though they still block input geometry.
 */
@Suppress("DEPRECATION")
internal fun selectObservationRoot(windows: List<AccessibilityWindowInfo>,
                                   inScope: (String) -> Boolean): AccessibilityNodeInfo? {
    val systemDialogPackages = setOf("com.android.permissioncontroller",
        "com.google.android.permissioncontroller", "com.android.packageinstaller", "android")
    fun rootOf(window: AccessibilityWindowInfo): AccessibilityNodeInfo? =
        if (Build.VERSION.SDK_INT >= 33)
            window.getRoot(AccessibilityNodeInfo.FLAG_PREFETCH_DESCENDANTS_DEPTH_FIRST or
                AccessibilityNodeInfo.FLAG_PREFETCH_UNINTERRUPTIBLE)
        else window.root

    val application = windows.filter { it.type == AccessibilityWindowInfo.TYPE_APPLICATION }
        .maxByOrNull { it.layer }
    val fallback = application?.let(::rootOf)
    val types = setOf(AccessibilityWindowInfo.TYPE_APPLICATION,
        AccessibilityWindowInfo.TYPE_SYSTEM, AccessibilityWindowInfo.TYPE_ACCESSIBILITY_OVERLAY)
    try {
        for (window in windows.filter { it !== application && it.type in types }
            .sortedByDescending { it.layer }) {
            if (application != null && window.layer <= application.layer) continue
            val root = rootOf(window) ?: continue
            val pkg = root.packageName?.toString()
            val applicationOwned = window.type == AccessibilityWindowInfo.TYPE_APPLICATION && pkg != null && inScope(pkg)
            // System gesture strips also belong to "android" and sit above the app.
            // Keep them in touch geometry, but a passive strip cannot own the UI tree.
            val passiveSystemView = pkg == "android" && !window.isActive && !window.isFocused &&
                root.childCount == 0 && !root.isClickable && !root.isFocusable
            if (pkg != null && (applicationOwned || pkg in systemDialogPackages && !passiveSystemView)) {
                fallback?.recycle()
                return root
            }
            root.recycle()
        }
        return fallback
    } catch (error: Exception) {
        fallback?.recycle()
        throw error
    }
}
