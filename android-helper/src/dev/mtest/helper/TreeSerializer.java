package dev.mtest.helper;

import android.graphics.Rect;
import android.os.SystemClock;
import android.os.Build;
import android.view.accessibility.AccessibilityNodeInfo;
import org.json.JSONArray;
import org.json.JSONObject;

/** Adapted from GoblinX ViewTreeSerializer (6f5525c1); see PROVENANCE.md. */
final class TreeSerializer {
    int count = 0;
    private final long deadline;
    private final boolean refreshNodes;
    TreeSerializer(long deadline, boolean refreshNodes) { this.deadline = deadline; this.refreshNodes = refreshNodes; }
    private void checkDeadline() {
        if (SystemClock.elapsedRealtime() >= deadline) throw new IllegalStateException("READ_TIMEOUT");
    }
    JSONObject node(AccessibilityNodeInfo node, String path, int depth) throws Exception {
        checkDeadline();
        if(refreshNodes && !node.refresh())throw new IllegalStateException("STALE_NODE");
        if (depth > 80 || ++count > 12000) throw new IllegalStateException("TREE_LIMIT");
        Rect rect = new Rect(); node.getBoundsInScreen(rect);
        boolean password = node.isPassword();
        JSONObject result = new JSONObject()
            .put("drawingOrder", node.getDrawingOrder()).put("nodeId", path).put("windowId", node.getWindowId())
            .put("package", string(node.getPackageName()))
            .put("class", string(node.getClassName()))
            .put("resource-id", node.getViewIdResourceName() == null ? "" : node.getViewIdResourceName())
            .put("text", textValue(node))
            .put("content-desc", password ? "" : string(node.getContentDescription()))
            .put("password", password).put("enabled", node.isEnabled())
            .put("visible", node.isVisibleToUser()).put("clickable", node.isClickable())
            .put("editable", node.isEditable()).put("checked", node.isChecked())
            .put("focused", node.isFocused()).put("selected", node.isSelected()).put("scrollable", node.isScrollable())
            .put("bounds", new JSONArray(new int[]{rect.left, rect.top, rect.right, rect.bottom}));
        JSONArray children = new JSONArray();
        // The host excludes invisible subtrees too. Do not spend binder reads on
        // descendants that can never supply a visible target for this snapshot.
        if (!node.isVisibleToUser()) return result.put("children", children);
        for (int i = 0; i < node.getChildCount(); i++) {
            checkDeadline();
            AccessibilityNodeInfo child = Build.VERSION.SDK_INT >= 33
                ? node.getChild(i, AccessibilityNodeInfo.FLAG_PREFETCH_DESCENDANTS_DEPTH_FIRST | AccessibilityNodeInfo.FLAG_PREFETCH_UNINTERRUPTIBLE)
                : node.getChild(i);
            if (child == null) continue;
            try { children.put(node(child, path + "/" + i, depth + 1)); }
            finally { child.recycle(); }
        }
        checkDeadline();
        return result.put("children", children);
    }
    static String textValue(AccessibilityNodeInfo node) {
        return node.isPassword() || node.isShowingHintText() ? "" : string(node.getText());
    }
    static String string(CharSequence value) { return value == null ? "" : value.toString(); }
}
