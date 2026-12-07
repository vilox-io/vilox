package dev.vilox.mobile

import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.os.Bundle
import android.view.accessibility.AccessibilityNodeInfo
import androidx.core.view.accessibility.AccessibilityNodeInfoCompat

/** Text entry without an IME: direct AX assignment for replace, or end selection and clipboard paste for append. */
internal object TextInput {
    private fun has(node: AccessibilityNodeInfo, action: Int) = node.actionList.any { it.id == action }

    fun supported(node: AccessibilityNodeInfo, replace: Boolean): Boolean =
        if (replace) has(node, AccessibilityNodeInfo.ACTION_SET_TEXT)
        else TextEdit.exposedValue(node.text?.toString(), node.isEditable,
            AccessibilityNodeInfoCompat.wrap(node).isShowingHintText).isEmpty() ||
            has(node, AccessibilityNodeInfo.ACTION_SET_SELECTION)

    fun perform(context: Context, node: AccessibilityNodeInfo, text: String, replace: Boolean, end: Int): Boolean {
        if (replace) {
            if (!has(node, AccessibilityNodeInfo.ACTION_SET_TEXT)) return false
            return node.performAction(AccessibilityNodeInfo.ACTION_SET_TEXT,
                Bundle().apply { putCharSequence(AccessibilityNodeInfo.ACTION_ARGUMENT_SET_TEXT_CHARSEQUENCE, text) })
        }
        if (end > 0) {
            if (!has(node, AccessibilityNodeInfo.ACTION_SET_SELECTION)) return false
            val selected = node.performAction(AccessibilityNodeInfo.ACTION_SET_SELECTION,
                Bundle().apply {
                    putInt(AccessibilityNodeInfo.ACTION_ARGUMENT_SELECTION_START_INT, end)
                    putInt(AccessibilityNodeInfo.ACTION_ARGUMENT_SELECTION_END_INT, end)
                })
            if (!selected && !(node.refresh() &&
                    node.textSelectionStart == end && node.textSelectionEnd == end)) return false
        }
        val clipboard = context.getSystemService(ClipboardManager::class.java)
        clipboard.setPrimaryClip(ClipData.newPlainText("Vilox", text))
        return node.performAction(AccessibilityNodeInfo.ACTION_PASTE)
    }
}
