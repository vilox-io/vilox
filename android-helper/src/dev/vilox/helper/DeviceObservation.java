package dev.vilox.helper;

import android.graphics.Point;
import android.graphics.Rect;
import android.os.Build;
import android.os.SystemClock;
import android.view.Display;
import android.view.WindowManager;
import android.view.accessibility.AccessibilityEvent;
import android.view.accessibility.AccessibilityNodeInfo;
import android.view.accessibility.AccessibilityWindowInfo;
import dev.vilox.helper.artemis.HierarchyDumper;
import java.util.concurrent.atomic.AtomicLong;
import org.json.JSONArray;
import org.json.JSONObject;

/** Owns one observation transaction; the licensed ARTEMIS collector owns traversal. */
final class DeviceObservation {
    private final TreeService service;
    private final AtomicLong events = new AtomicLong();
    private final Object scrolling = new Object();
    private volatile long lastScroll;
    private long serial;
    private volatile long began, sampleBegan, rootRead, treeRead, ended, quietTime, priorRootTime, priorTreeTime, priorValidationTime;
    private volatile JSONObject geometry;
    private JSONArray collectionAttempts = new JSONArray();
    private SnapshotTargets targets;
    DeviceObservation(TreeService service) { this.service = service; }
    void invalidate() { targets = null; }
    SnapshotTargets targets() { return targets; }
    void event(AccessibilityEvent event) {
        events.incrementAndGet();
        if (event != null && event.getEventType() == AccessibilityEvent.TYPE_VIEW_SCROLLED) synchronized (scrolling) { lastScroll = SystemClock.elapsedRealtime(); scrolling.notifyAll(); }
    }
    void resetTimings() { began = sampleBegan = rootRead = treeRead = ended = quietTime = priorRootTime = priorTreeTime = priorValidationTime = 0; geometry = null; collectionAttempts = new JSONArray(); }
    JSONObject timings() throws Exception {
        long end = ended == 0 ? SystemClock.elapsedRealtime() : ended;
        return began == 0 ? new JSONObject() : new JSONObject().put("rootMs", priorRootTime + (rootRead == 0 ? end : rootRead) - sampleBegan)
            .put("traversalMs", priorTreeTime + (rootRead == 0 ? 0 : (treeRead == 0 ? end : treeRead) - rootRead))
            .put("validationMs", priorValidationTime + (treeRead == 0 ? 0 : end - treeRead)).put("scrollSettleMs", quietTime);
    }
    void diagnostics(JSONObject result) throws Exception { ended = SystemClock.elapsedRealtime(); result.put("collectorTimings", timings()).put("collectionAttempts", collectionAttempts); if (geometry != null) result.put("rootGeometry", geometry); }
    private void settle(int interval) throws Exception {
        if (interval < 0 || interval > 300) throw new IllegalStateException("INVALID_SCROLL_QUIET_INTERVAL");
        long start = SystemClock.elapsedRealtime();
        synchronized (scrolling) {
            while (lastScroll > 0 && SystemClock.elapsedRealtime() - lastScroll < interval) {
                long now = SystemClock.elapsedRealtime();
                withinReadBudget();
                if (now - start >= 500) throw new IllegalStateException("READ_MOVING");
                scrolling.wait(Math.max(1, Math.min(began + 1500 - now, Math.min(start + 500 - now, lastScroll + interval - now))));
            }
        }
        quietTime += SystemClock.elapsedRealtime() - start;
    }
    private Display display() { return ((WindowManager)service.getSystemService(TreeService.WINDOW_SERVICE)).getDefaultDisplay(); }
    private static Point size(Display display) { Point result = new Point(); display.getRealSize(result); if (result.x <= 0 || result.y <= 0) throw new IllegalStateException("SCREENSHOT_CONTEXT_UNAVAILABLE"); return result; }
    static String characters(CharSequence value) { return value == null ? "" : value.toString(); }
    static String text(AccessibilityNodeInfo node) { if (node.isPassword()) return ""; if (node.isShowingHintText()) return ""; return characters(node.getText()); }
    static String description(AccessibilityNodeInfo node) { return node.isPassword() ? "" : characters(node.getContentDescription()); }
    static JSONArray bounds(Rect rect) throws Exception { return new JSONArray(new int[]{rect.left, rect.top, rect.right, rect.bottom}); }
    static Rect rectangle(JSONArray bounds) throws Exception { if (bounds == null || bounds.length() != 4) throw new IllegalStateException("READ_FAILED"); return new Rect(bounds.getInt(0), bounds.getInt(1), bounds.getInt(2), bounds.getInt(3)); }
    private JSONObject context(TreeService.Operation operation) throws Exception {
        operation.requireCurrent(); service.requireUnlocked();
        Display display = display(); Point size = size(display);
        AccessibilityNodeInfo root = service.root();
        if (root == null) throw new IllegalStateException("NO_ACTIVE_WINDOW");
        try {
            if (!root.refresh()) throw new IllegalStateException("STALE_ACTIVE_ROOT");
            AccessibilityWindowInfo window = root.getWindow();
            if (window == null) throw new IllegalStateException("SCREENSHOT_CONTEXT_UNAVAILABLE");
            try { if (window.getDisplayId() != Display.DEFAULT_DISPLAY) throw new IllegalStateException("SCREENSHOT_DISPLAY_UNSUPPORTED"); } finally { window.recycle(); }
            String app = characters(root.getPackageName());
            if (app.isEmpty()) throw new IllegalStateException("SCREENSHOT_CONTEXT_UNAVAILABLE");
            Rect rect = new Rect(); root.getBoundsInScreen(rect);
            return new JSONObject().put("appId", app).put("windowId", root.getWindowId()).put("bounds", bounds(rect))
                .put("width", size.x).put("height", size.y).put("rotation", display.getRotation());
        } finally { root.recycle(); }
    }
    JSONObject capture(TreeService.Operation operation) throws Exception {
        invalidate();
        if (Build.VERSION.SDK_INT < 30) throw new IllegalStateException("SCREENSHOT_UNSUPPORTED");
        operation.phase = "screenshot-interval"; ScreenCapture.awaitInterval();
        operation.phase = "screenshot-context"; JSONObject first = context(operation);
        operation.phase = "screenshot"; JSONObject image = ScreenCapture.capture(service, operation);
        operation.phase = "screenshot-validation"; JSONObject last = context(operation);
        if (!first.toString().equals(last.toString())) throw new IllegalStateException("SCREENSHOT_CONTEXT_CHANGED");
        if (image.getInt("width") != last.getInt("width") || image.getInt("height") != last.getInt("height")) throw new IllegalStateException("SCREENSHOT_DISPLAY_CHANGED");
        return new JSONObject().put("ok", true).put("unlocked", true).put("image", image).put("context", last);
    }
    JSONObject collect(JSONObject input, TreeService.Operation operation) throws Exception {
        invalidate(); began = sampleBegan = SystemClock.elapsedRealtime();
        boolean cold = input.optBoolean("clearCache"), all = input.optString("scope", "active").equals("all");
        if (cold && Build.VERSION.SDK_INT < 33) { operation.phase = "cache-clear"; throw new IllegalStateException("CACHE_CLEAR_UNSUPPORTED"); }
        JSONObject result = SnapshotAcquisition.collect(all && input.optBoolean("includeInvisible"), began + 1500, SystemClock::elapsedRealtime,
            () -> collectSample(input, operation, cold, all));
        String token = service.instance + ":" + (++serial);
        SnapshotTargets selected = new SnapshotTargets(token, result.getString("appId"), result.getInt("activeWindowId"), result.getJSONArray("hierarchy"));
        withinReadBudget(); targets = selected;
        return result.put("snapshotId", token).put("collectionAttempts", collectionAttempts).put("collectorTimings", timings());
    }
    private SnapshotAcquisition.Sample<JSONObject> collectSample(JSONObject input, TreeService.Operation operation, boolean cold, boolean all) throws Exception {
        if (ended != 0) { priorRootTime += rootRead - sampleBegan; priorTreeTime += treeRead - rootRead; priorValidationTime += ended - treeRead; }
        sampleBegan = SystemClock.elapsedRealtime(); rootRead = treeRead = ended = 0; geometry = null;
        operation.requireCurrent(); withinReadBudget();
        service.requireUnlocked(); operation.phase = "scroll-settle"; settle(input.optInt("scrollQuietMs", 100));
        long revision = events.get(); Display display = display(); Point firstSize = size(display); int rotation = display.getRotation();
        operation.phase = cold ? "cache-clear" : "fresh-root";
        if (cold && !service.clearCache()) throw new IllegalStateException("CACHE_CLEAR_FAILED");
        operation.phase = "fresh-root";
        AccessibilityNodeInfo first = service.root();
        if (first == null) throw new IllegalStateException("NO_ACTIVE_WINDOW");
        int window; String app; Rect before = new Rect();
        try {
            if (!first.refresh()) throw new IllegalStateException("STALE_ACTIVE_ROOT");
            window = first.getWindowId(); app = characters(first.getPackageName()); first.getBoundsInScreen(before);
            if (!cold && Build.VERSION.SDK_INT >= 33 && !service.clearCachedSubtree(first)) throw new IllegalStateException("CACHE_CLEAR_FAILED");
        } finally { first.recycle(); }
        rootRead = SystemClock.elapsedRealtime(); operation.phase = "artemis-multi-window-tree";
        HierarchyDumper.DumpOptions options = new HierarchyDumper.DumpOptions();
        options.wantTree = true; options.wantXml = false; options.includeInvisible = input.optBoolean("includeInvisible");
        options.prefetchChildren = input.optBoolean("childPrefetch", true); options.activeWindowId = all ? -1 : window; options.deadlineElapsedMs = began + 1500;
        JSONObject dump = HierarchyDumper.dump(service, options); treeRead = SystemClock.elapsedRealtime();
        JSONArray incompleteReasons = dump.optJSONArray("incomplete_reasons");
        if (incompleteReasons == null) incompleteReasons = new JSONArray();
        JSONObject attempt = new JSONObject().put("elapsedMs", treeRead - sampleBegan).put("nodeCount", dump.optInt("node_count"))
            .put("incomplete", dump.optBoolean("incomplete")).put("truncated", dump.optBoolean("truncated"))
            .put("eventRevisionBefore", revision).put("eventRevisionAfter", events.get()).put("incompleteReasons", incompleteReasons)
            .put("prefetch", options.prefetchChildren ? "depth-first" : "none").put("validated", false);
        collectionAttempts.put(attempt);
        withinReadBudget(); if (!dump.optBoolean("success")) throw new IllegalStateException("READ_FAILED");
        JSONArray hierarchy = dump.optJSONArray("tree");
        if (hierarchy == null) { hierarchy = new JSONArray(); if (dump.optJSONObject("tree") != null) hierarchy.put(dump.getJSONObject("tree")); }
        JSONArray windows = new JSONArray(); Rect collected = null;
        for (int index = 0; index < hierarchy.length(); index++) {
            JSONObject root = hierarchy.getJSONObject(index); int id = root.optInt("window_id", -1); root.put("windowId", id);
            String type = root.optString("window_type");
            windows.put(new JSONObject().put("id", id).put("type", type.equals("application") ? 1 : type.equals("input_method") ? 2 : type.equals("system") ? 3 : type.equals("accessibility_overlay") ? 4 : 5).put("layer", root.optInt("window_layer")));
            if (id == window && app.equals(root.optString("package"))) collected = rectangle(root.optJSONArray("rawBounds"));
        }
        if (collected == null) throw new IllegalStateException("WINDOW_CHANGED");
        operation.phase = "validate-root";
        AccessibilityNodeInfo last = service.root();
        if (last == null) throw new IllegalStateException("WINDOW_CHANGED");
        try {
            if (!last.refresh() || last.getWindowId() != window || !app.equals(characters(last.getPackageName()))) throw new IllegalStateException("WINDOW_CHANGED");
            Rect after = new Rect(); last.getBoundsInScreen(after);
            boolean equal = before.equals(collected) && before.equals(after);
            geometry = new JSONObject().put("before", bounds(before)).put("collected", bounds(collected)).put("after", bounds(after)).put("consistent", equal);
            if (!equal) {
                boolean cleared = Build.VERSION.SDK_INT >= 33 && service.clearCachedSubtree(last); geometry.put("subtreeInvalidated", cleared);
                if (Build.VERSION.SDK_INT >= 33 && !cleared) throw new IllegalStateException("CACHE_CLEAR_FAILED");
                throw new IllegalStateException("READ_MOVING");
            }
        } finally { last.recycle(); }
        Point lastSize = size(display);
        if (rotation != display.getRotation() || !firstSize.equals(lastSize) || dump.optInt("width") != firstSize.x || dump.optInt("height") != firstSize.y) throw new IllegalStateException("DISPLAY_CHANGED");
        operation.requireCurrent(); service.requireUnlocked(); withinReadBudget();
        ended = SystemClock.elapsedRealtime();
        long lastRevision = events.get();
        attempt.put("elapsedMs", ended - sampleBegan).put("eventRevisionAfter", lastRevision).put("validated", true);
        JSONObject result = new JSONObject().put("ok", true).put("actionsAvailable", true).put("appId", app).put("activeWindowId", window)
            .put("collector", "artemis").put("collectorRevision", TreeService.collectorRevision()).put("visibilityModel", "ancestor-clipped").put("unlocked", true)
            .put("cachePolicy", cold ? "explicit-clear" : Build.VERSION.SDK_INT >= 33 ? "active-subtree-batch" : "framework-events")
            .put("eventRevisionBefore", revision).put("eventRevisionAfter", lastRevision).put("capturedAtMs", System.currentTimeMillis())
            .put("captureStartedElapsedMs", began).put("captureFinishedElapsedMs", ended).put("rootGeometry", geometry).put("collectorTimings", timings())
            .put("screen", new JSONObject().put("width", firstSize.x).put("height", firstSize.y).put("rotation", rotation))
            .put("hierarchy", hierarchy).put("windows", windows).put("nodeCount", dump.optInt("node_count"))
            .put("truncated", dump.optBoolean("truncated")).put("incomplete", dump.optBoolean("incomplete"))
            .put("incompleteReasons", incompleteReasons)
            .put("treeComplete", !dump.optBoolean("truncated") && !dump.optBoolean("incomplete") && dump.optInt("skipped_invisible") == 0)
            .put("treeScope", all ? (options.includeInvisible ? "all-unfiltered-windows" : "all-interactive-windows") : "active-window-and-ime-with-occluders");
        String context = new JSONArray().put(app).put(window).put(firstSize.x).put(firstSize.y).put(rotation).toString();
        return new SnapshotAcquisition.Sample<>(result, context, dump.optBoolean("incomplete"), dump.optBoolean("truncated"), revision, lastRevision);
    }
    private void withinReadBudget() { if (SystemClock.elapsedRealtime() - began >= 1500) throw new IllegalStateException("READ_TIMEOUT"); }
}
