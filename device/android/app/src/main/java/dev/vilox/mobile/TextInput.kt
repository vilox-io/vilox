package dev.vilox.mobile

import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.os.Bundle
import android.view.accessibility.AccessibilityNodeInfo

/** Text entry without an IME: direct AX assignment, or clipboard paste when the editor exposes it. */
internal object TextInput {
    private fun has(node: AccessibilityNodeInfo, action: Int) = node.actionList.any { it.id == action }

    fun supported(node: AccessibilityNodeInfo, replace: Boolean): Boolean =
        has(node, AccessibilityNodeInfo.ACTION_SET_TEXT) ||
            (!replace && has(node, AccessibilityNodeInfo.ACTION_PASTE))

    fun perform(context: Context, node: AccessibilityNodeInfo, text: String, appended: String, replace: Boolean): Boolean {
        if (has(node, AccessibilityNodeInfo.ACTION_SET_TEXT))
            return node.performAction(AccessibilityNodeInfo.ACTION_SET_TEXT,
                Bundle().apply { putCharSequence(AccessibilityNodeInfo.ACTION_ARGUMENT_SET_TEXT_CHARSEQUENCE, text) })
        if (replace || !has(node, AccessibilityNodeInfo.ACTION_PASTE)) return false
        val clipboard = context.getSystemService(ClipboardManager::class.java)
        clipboard.setPrimaryClip(ClipData.newPlainText("Vilox", appended))
        return node.performAction(AccessibilityNodeInfo.ACTION_FOCUS) &&
            node.performAction(AccessibilityNodeInfo.ACTION_PASTE)
    }
}
