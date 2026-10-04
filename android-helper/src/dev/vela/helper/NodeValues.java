package dev.vela.helper;

import android.view.accessibility.AccessibilityNodeInfo;

/** Shared redaction and null normalization for snapshots and guarded actions. */
final class NodeValues {
    private NodeValues() {}

    static String textValue(AccessibilityNodeInfo node) {
        return node.isPassword() || node.isShowingHintText() ? "" : string(node.getText());
    }

    static String string(CharSequence value) {
        return value == null ? "" : value.toString();
    }
}
