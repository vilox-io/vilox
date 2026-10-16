package dev.vilox.helper;

import android.graphics.Rect;
import android.os.Build;
import android.os.SystemClock;
import android.view.accessibility.AccessibilityNodeInfo;
import android.view.accessibility.AccessibilityWindowInfo;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import org.json.JSONArray;
import org.json.JSONObject;

/** Immutable target signatures from a successful observation, never cached native nodes. */
final class SnapshotTargets {
    final String token, app;
    final int activeWindow;
    private final long captured = SystemClock.elapsedRealtime();
    private final Map<String, Signature> nodes = new HashMap<>();
    private static final class Signature {
        final Rect bounds;
        final String resource, className, app, text, description;
        final boolean checked;
        Signature(JSONObject node) throws Exception {
            bounds = DeviceObservation.rectangle(node.optJSONArray("rawBounds")); resource = node.optString("resource-id");
            className = node.optString("class"); app = node.optString("package"); text = node.optString("text"); description = node.optString("content-desc"); checked = node.optBoolean("checked");
        }
        boolean matches(AccessibilityNodeInfo node) {
            Rect actual = new Rect(); node.getBoundsInScreen(actual);
            return bounds.equals(actual) && resource.equals(DeviceObservation.characters(node.getViewIdResourceName()))
                && className.equals(DeviceObservation.characters(node.getClassName())) && app.equals(DeviceObservation.characters(node.getPackageName()))
                && text.equals(DeviceObservation.text(node)) && description.equals(DeviceObservation.description(node));
        }
    }
    SnapshotTargets(String token, String app, int window, JSONArray hierarchy) throws Exception { this.token = token; this.app = app; activeWindow = window; index(hierarchy); }
    private void index(JSONArray children) throws Exception {
        for (int i = 0; i < children.length(); i++) {
            JSONObject node = children.getJSONObject(i); String id = node.getString("nodeId");
            if (nodes.put(id, new Signature(node)) != null) throw new IllegalStateException("READ_FAILED");
            JSONArray descendants = node.optJSONArray("children"); if (descendants != null) index(descendants);
        }
    }
    void requireFresh(JSONObject input) { if (!token.equals(input.optString("snapshotId")) || SystemClock.elapsedRealtime() - captured > 5000) throw new IllegalStateException("STALE_ACTION_SNAPSHOT"); }
    boolean checked(String id) { return nodes.get(id).checked; }
    AccessibilityNodeInfo resolve(TreeService service, AccessibilityNodeInfo active, JSONObject input) throws Exception {
        String id = input.optString("nativeId"); Signature signature = nodes.get(id);
        if (signature == null) throw new IllegalStateException("TARGET_MISSING");
        String[] path = id.split("/"); AccessibilityNodeInfo node = null;
        try {
            if (path[0].equals("w" + active.getWindowId())) node = AccessibilityNodeInfo.obtain(active);
            else {
                List<AccessibilityWindowInfo> windows = service.getWindows();
                if (windows != null) for (AccessibilityWindowInfo window : windows) try {
                    if (path[0].equals("w" + window.getId()) && node == null) node = Build.VERSION.SDK_INT >= 33 ? window.getRoot(0) : window.getRoot();
                } finally { window.recycle(); }
            }
            for (int part = 1; node != null && part < path.length; part++) {
                int child = Integer.parseInt(path[part]);
                AccessibilityNodeInfo next = Build.VERSION.SDK_INT >= 33 ? node.getChild(child, 0) : node.getChild(child);
                node.recycle(); node = next;
            }
            boolean protectedFill = input.optString("type").equals("fill") && input.optBoolean("sensitive");
            if (node == null || !node.refresh() || !node.isVisibleToUser() || !node.isEnabled() || (node.isPassword() && !protectedFill) || !signature.matches(node)) throw new IllegalStateException("TARGET_CHANGED");
            AccessibilityNodeInfo owned = node; node = null; return owned;
        } finally { if (node != null) node.recycle(); }
    }
}
