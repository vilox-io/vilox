package dev.vela.helper;

import android.accessibilityservice.AccessibilityService;
import android.accessibilityservice.AccessibilityServiceInfo;
import android.content.Intent;
import android.app.KeyguardManager;
import android.os.PowerManager;
import dev.vela.helper.artemis.HierarchyDumper;
import android.graphics.Point;
import android.graphics.Path;
import android.graphics.Rect;
import android.os.Bundle;
import android.os.Build;
import android.os.Handler;
import android.os.Looper;
import android.accessibilityservice.GestureDescription;
import android.os.SystemClock;
import android.view.WindowManager;
import android.view.Display;
import android.view.accessibility.AccessibilityEvent;
import android.view.accessibility.AccessibilityNodeInfo;
import android.view.accessibility.AccessibilityWindowInfo;
import java.util.List;
import java.util.UUID;
import java.util.concurrent.*;
import java.util.concurrent.atomic.AtomicLong;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.atomic.AtomicReference;
import org.json.JSONArray;
import org.json.JSONObject;

/** Bounded local device service. Actions require the last fresh snapshot and an explicit target. */
public final class TreeService extends AccessibilityService {
    private static final int COLLECTOR_REVISION = 34;
    private static final String SOCKET_NAME = "vela_a11y_v1";
    private static final AtomicReference<TreeService> activeService = new AtomicReference<>();
    // A Binder call may outlive a service reconnect. Keep one process-wide lane;
    // no new service may replace its executor while native work is still running.
    private static final ThreadPoolExecutor nativeOperations = new ThreadPoolExecutor(1, 1, 30, TimeUnit.SECONDS, new SynchronousQueue<>(),
        runnable -> { Thread thread=new Thread(runnable,"vela-native-operation");thread.setDaemon(true);return thread; });
    static boolean isListening() { TreeService service=activeService.get();return service!=null&&service.endpoint!=null&&service.endpoint.isListening(); }
    static int collectorRevision() { return COLLECTOR_REVISION; }
    private volatile String lastSnapshot = "";
    private volatile long lastSnapshotAt;
    private final java.util.Map<String, JSONObject> lastNodes = new java.util.HashMap<>();
    private volatile boolean actionDispatched;
    private void indexNodes(JSONObject node) throws Exception {
        lastNodes.put(node.getString("nodeId"), node);
        JSONArray children = node.optJSONArray("children");
        if (children != null) for (int i=0; i<children.length(); i++) indexNodes(children.getJSONObject(i));
    }
    private AccessibilityNodeInfo resolveTarget(JSONObject request, AccessibilityNodeInfo active) throws Exception {
        String path = request.optString("nativeId");
        JSONObject expected = lastNodes.get(path);
        if (expected == null) throw new IllegalStateException("TARGET_MISSING");
        String[] parts = path.split("/");
        AccessibilityNodeInfo node = null;
        if (parts[0].equals("w"+active.getWindowId())) node = AccessibilityNodeInfo.obtain(active);
        else {
            List<AccessibilityWindowInfo> windows = getWindows();
            if (windows != null) for (AccessibilityWindowInfo window : windows) {
                try { if (parts[0].equals("w"+window.getId())) node=Build.VERSION.SDK_INT >= 33 ? window.getRoot(0) : window.getRoot(); }
                finally { window.recycle(); }
            }
        }
        try {
            for (int i=1; node!=null && i<parts.length; i++) {
                // Cache misses during validation must not start a new asynchronous batch.
                int index = Integer.parseInt(parts[i]);
                AccessibilityNodeInfo next=Build.VERSION.SDK_INT >= 33 ? node.getChild(index,0) : node.getChild(index); node.recycle(); node=next;
            }
            if (node==null || !node.refresh() || !node.isVisibleToUser() || !node.isEnabled() || (node.isPassword() && !("fill".equals(request.optString("type")) && request.optBoolean("sensitive", false))))
                throw new IllegalStateException("TARGET_CHANGED");
            Rect rect=new Rect(); node.getBoundsInScreen(rect);
            JSONArray b=expected.getJSONArray("rawBounds");
            if (rect.left!=b.getInt(0) || rect.top!=b.getInt(1) || rect.right!=b.getInt(2) || rect.bottom!=b.getInt(3)
                || !NodeValues.string(node.getViewIdResourceName()).equals(expected.optString("resource-id"))
                || !NodeValues.string(node.getClassName()).equals(expected.optString("class"))
                || !NodeValues.string(node.getPackageName()).equals(expected.optString("package"))
                || !NodeValues.textValue(node).equals(expected.optString("text"))
                || !(node.isPassword() ? "" : NodeValues.string(node.getContentDescription())).equals(expected.optString("content-desc")))
                throw new IllegalStateException("TARGET_CHANGED");
            AccessibilityNodeInfo result=node; node=null; return result;
        } finally { if(node!=null)node.recycle(); }
    }
    private volatile String lastApp = "";
    private volatile DeviceEndpoint endpoint;
    private final Handler lifecycle = new Handler(Looper.getMainLooper());
    private volatile int endpointFailures;
    private final AtomicLong runtimeGeneration = new AtomicLong();
    private final AtomicLong sequence = new AtomicLong();
    private final AtomicLong eventRevision = new AtomicLong();
    private final String instance = UUID.randomUUID().toString();
    private volatile long operationGeneration;
    private final AtomicBoolean readBusy = new AtomicBoolean();
    private volatile String phase = "idle";
    private volatile long operationStartedAt;
    private volatile String lastFailurePhase = "";
    private volatile long lastOperationDurationMs;
    // Written by the single reader and retained on failures as well as success.
    private volatile long snapshotStartedAt, rootFinishedAt, treeFinishedAt;
    private volatile JSONObject rootGeometry;
    private final Object scrollMonitor = new Object();
    private volatile long lastScrollEventAt, scrollSettleMs;
    private JSONObject collectorTimings() throws Exception {
        long end = readBusy.get() ? SystemClock.elapsedRealtime() : operationStartedAt + lastOperationDurationMs;
        if (snapshotStartedAt == 0) return new JSONObject();
        long rootEnd = rootFinishedAt == 0 ? end : rootFinishedAt;
        long treeEnd = treeFinishedAt == 0 ? end : treeFinishedAt;
        return new JSONObject().put("rootMs", Math.max(0, rootEnd-snapshotStartedAt))
            .put("traversalMs", rootFinishedAt == 0 ? 0 : Math.max(0, treeEnd-rootFinishedAt))
            .put("validationMs", treeFinishedAt == 0 ? 0 : Math.max(0, end-treeFinishedAt)).put("scrollSettleMs", scrollSettleMs);
    }
    private JSONObject health() throws Exception {
        return new JSONObject().put("ok", true).put("collectorRevision", COLLECTOR_REVISION).put("instance", instance)
            .put("screenshotBackend", Build.VERSION.SDK_INT >= 30 ? "accessibility" : "adb")
            .put("collectorTimings", collectorTimings())
            .put("lastFailurePhase", lastFailurePhase).put("lastOperationDurationMs", lastOperationDurationMs)
            .put("connected", endpoint != null && endpoint.isListening()).put("busy", readBusy.get() || nativeOperations.getActiveCount()>0 || ClipboardActivity.hasPending()).put("phase", phase)
            .put("operationAgeMs", readBusy.get() ? SystemClock.elapsedRealtime()-operationStartedAt : 0);
    }

    @Override public void onServiceConnected() { startRuntime(); }
    private synchronized void startRuntime() {
        if (endpoint != null) return;
        TreeService previous = activeService.getAndSet(this);
        if (previous != null && previous != this) previous.stop();
        AccessibilityServiceInfo info = getServiceInfo();
        info.eventTypes = AccessibilityEvent.TYPES_ALL_MASK;
        info.flags |= AccessibilityServiceInfo.FLAG_RETRIEVE_INTERACTIVE_WINDOWS
            | AccessibilityServiceInfo.FLAG_REPORT_VIEW_IDS;
        info.flags |= AccessibilityServiceInfo.FLAG_INCLUDE_NOT_IMPORTANT_VIEWS;
        setServiceInfo(info);
        final long generation = runtimeGeneration.incrementAndGet();
        endpoint = new DeviceEndpoint(SOCKET_NAME, request -> handleRequest(request, generation), () -> {
            if (runtimeGeneration.get() != generation || activeService.get() != this) return;
            int failures = ++endpointFailures;
            long delay = Math.min(2000L, 250L << Math.min(failures - 1, 3));
            lifecycle.postDelayed(() -> restartEndpoint(generation), delay);
        });
        endpoint.start();
    }
    private synchronized void restartEndpoint(long generation) {
        if (runtimeGeneration.get() != generation || activeService.get() != this || getServiceInfo() == null) return;
        if (endpoint != null) endpoint.close();
        endpoint = null;
        startRuntime();
    }
    private JSONObject handleRequest(JSONObject request, long generation) throws Exception {
        endpointFailures = 0;
        String requestId = "";
        String requestedCommand = "";
        boolean ownsOperation = false;
        boolean submitted = false;
        JSONObject reply;
        try {
            if (activeService.get()!=this || runtimeGeneration.get()!=generation) throw new IllegalStateException("SERVICE_DISCONNECTED");
            requestId = request.getString("requestId");
            if (requestId.length() > 128 || request.getInt("protocol") != 1)
                throw new IllegalArgumentException("UNSUPPORTED_REQUEST");
            String command = request.getString("command"); requestedCommand = command;
            if ("health".equals(command)) reply = health();
            else {
                if (!"snapshot".equals(command) && !"screenshot".equals(command) && !"action".equals(command) && !"clipboard".equals(command) && !"permissions".equals(command)) throw new IllegalStateException("UNSUPPORTED_COMMAND");
                if (ClipboardActivity.hasPending()) throw new IllegalStateException("CLIPBOARD_CLEANUP_PENDING");
                if (!readBusy.compareAndSet(false, true)) throw new IllegalStateException("READ_BUSY");
                ownsOperation = true; actionDispatched = false;
                operationGeneration = generation;
                operationStartedAt = SystemClock.elapsedRealtime(); lastFailurePhase = ""; phase = command;
                snapshotStartedAt = 0; rootFinishedAt = 0; treeFinishedAt = 0;
                rootGeometry = null;
                Future<JSONObject> future;
                try {
                    future = nativeOperations.submit(() -> {
                        try {
                            requireCurrentService();
                            if ("permissions".equals(command)) return new JSONObject().put("ok",true).put("result",PermissionState.read(this,request));
                            if ("clipboard".equals(command)) { requireUnlocked(); lastSnapshot=""; lastNodes.clear(); requireActionBudget(); actionDispatched=true; return new JSONObject().put("ok",true).put("result",ClipboardActivity.execute(this,request)); }
                            if ("screenshot".equals(command)) return screenshot();
                            if ("snapshot".equals(command)) {
                                JSONObject result;
                                try { result = snapshot(request.optBoolean("clearCache", false), request.optString("scope", "active").equals("all"), request.optBoolean("includeInvisible", false), request.optBoolean("childPrefetch", true), request.optInt("scrollQuietMs", 100)); }
                                catch (Exception e) {
                                    lastFailurePhase = phase;
                                    result = new JSONObject().put("ok", false)
                                        .put("error", e instanceof IllegalStateException ? e.getMessage() : "READ_FAILED");
                                }
                                if (rootGeometry != null) result.put("rootGeometry", rootGeometry);
                                requireCurrentService();
                                // Capture while this worker still owns the operation.
                                return result.put("collectorTimings", collectorTimings());
                            }
                            JSONObject result;
                            try { result = action(request); }
                            catch (Exception e) { result = new JSONObject().put("ok", false).put("error", e instanceof IllegalStateException ? e.getMessage() : "ACTION_FAILED"); }
                            if (!result.has("actionStatus")) result.put("actionStatus", result.optBoolean("ok") ? "completed" : actionDispatched ? "unknown" : "rejected").put("dispatched", actionDispatched);
                            return result;
                        }
                        catch (Exception e) { lastFailurePhase = phase; throw e; }
                        finally { if(runtimeGeneration.get()!=generation)lastSnapshot="";lastOperationDurationMs = SystemClock.elapsedRealtime()-operationStartedAt; phase = "idle"; readBusy.set(false); }
                    });
                    submitted = true;
                } catch (RejectedExecutionException e) { phase = "idle"; readBusy.set(false); throw e; }
                try { reply = future.get(5500, TimeUnit.MILLISECONDS); }
                catch (TimeoutException e) { throw new IllegalStateException("READ_TIMEOUT"); }
                catch (ExecutionException e) { if (e.getCause() instanceof IllegalStateException) throw (IllegalStateException)e.getCause(); throw e; }
                // Keep ownership until the worker actually exits. Never replay a timed-out action.
            }
        } catch (RejectedExecutionException e) { reply = new JSONObject().put("ok", false).put("error", "READ_BUSY"); }
        catch (Exception e) { reply = new JSONObject().put("ok", false).put("error", e instanceof IllegalStateException ? e.getMessage() : "READ_FAILED"); }
        if ("action".equals(requestedCommand) && !reply.has("actionStatus")) {
            boolean dispatched = ownsOperation && (actionDispatched || submitted);
            reply.put("actionStatus", reply.optBoolean("ok") ? "completed" : dispatched ? "unknown" : "rejected")
                .put("dispatched", dispatched);
        }
        reply.put("protocol", 1).put("requestId", requestId).put("collectorRevision", COLLECTOR_REVISION).put("instance", instance).put("phase", phase).put("failurePhase", lastFailurePhase).put("operationDurationMs", lastOperationDurationMs).put("busy", readBusy.get() || nativeOperations.getActiveCount()>0 || ClipboardActivity.hasPending());
        return reply;
    }
    private void requireUnlocked() {
        KeyguardManager keyguard = (KeyguardManager)getSystemService(KEYGUARD_SERVICE);
        PowerManager power = (PowerManager)getSystemService(POWER_SERVICE);
        if (keyguard == null || power == null || keyguard.isKeyguardLocked() || !power.isInteractive())
            throw new IllegalStateException("DEVICE_LOCKED");
    }
    private void requireActionBudget() {
        requireCurrentService();
        if(SystemClock.elapsedRealtime()-operationStartedAt>=5000)
            throw new IllegalStateException("ACTION_DEADLINE_EXCEEDED");
    }
    private void requireCurrentService() {
        if(activeService.get()!=this || runtimeGeneration.get()!=operationGeneration)
            throw new IllegalStateException("SERVICE_DISCONNECTED");
    }
    private AccessibilityNodeInfo validationRoot() {
        // Root validation must not launch an asynchronous prefetch whose older
        // viewport result can satisfy the next refresh in the app process.
        return Build.VERSION.SDK_INT >= 33 ? getRootInActiveWindow(0) : getRootInActiveWindow();
    }
    private JSONObject screenContext() throws Exception {
        requireCurrentService();requireUnlocked();
        Display display = ((WindowManager)getSystemService(WINDOW_SERVICE)).getDefaultDisplay();
        Point size = new Point();display.getRealSize(size);
        AccessibilityNodeInfo root = validationRoot();
        if (root == null) throw new IllegalStateException("NO_ACTIVE_WINDOW");
        try {
            if (!root.refresh()) throw new IllegalStateException("STALE_ACTIVE_ROOT");
            AccessibilityWindowInfo window = root.getWindow();
            if (window == null) throw new IllegalStateException("SCREENSHOT_CONTEXT_UNAVAILABLE");
            try { if (window.getDisplayId() != Display.DEFAULT_DISPLAY) throw new IllegalStateException("SCREENSHOT_DISPLAY_UNSUPPORTED"); }
            finally { window.recycle(); }
            String app = NodeValues.string(root.getPackageName());
            if (app.isEmpty() || size.x <= 0 || size.y <= 0) throw new IllegalStateException("SCREENSHOT_CONTEXT_UNAVAILABLE");
            Rect bounds = new Rect();root.getBoundsInScreen(bounds);
            return new JSONObject().put("appId", app).put("windowId", root.getWindowId())
                .put("bounds", new JSONArray(new int[]{bounds.left,bounds.top,bounds.right,bounds.bottom}))
                .put("width", size.x).put("height", size.y).put("rotation", display.getRotation());
        } finally { root.recycle(); }
    }
    private JSONObject screenshot() throws Exception {
        lastSnapshot = "";lastNodes.clear();
        if (Build.VERSION.SDK_INT < 30) throw new IllegalStateException("SCREENSHOT_UNSUPPORTED");
        phase = "screenshot-interval";ScreenCapture.awaitInterval();
        phase = "screenshot-context";JSONObject before = screenContext();
        phase = "screenshot";JSONObject image = ScreenCapture.capture(this);
        phase = "screenshot-validation";JSONObject after = screenContext();
        if (!before.toString().equals(after.toString())) throw new IllegalStateException("SCREENSHOT_CONTEXT_CHANGED");
        if (image.getInt("width") != after.getInt("width") || image.getInt("height") != after.getInt("height"))
            throw new IllegalStateException("SCREENSHOT_DISPLAY_CHANGED");
        return new JSONObject().put("ok", true).put("image", image).put("context", after).put("unlocked", true);
    }
    private JSONObject snapshot(boolean clearFrameworkCache, boolean allWindows, boolean includeInvisible, boolean childPrefetch, int scrollQuietMs) throws Exception {
        if (clearFrameworkCache && Build.VERSION.SDK_INT < 33) {
            snapshotStartedAt = SystemClock.elapsedRealtime();
            rootFinishedAt = 0; treeFinishedAt = 0; scrollSettleMs = 0;
            phase = "cache-clear";
            throw new IllegalStateException("CACHE_CLEAR_UNSUPPORTED");
        }
        requireUnlocked();
        long started = SystemClock.elapsedRealtime();
        snapshotStartedAt = started;
        phase = "scroll-settle"; scrollSettleMs=0;
        if(scrollQuietMs<0||scrollQuietMs>300)throw new IllegalArgumentException("INVALID_SCROLL_QUIET_INTERVAL");
        // A completed gesture can leave the target app flinging. Wait on actual scroll
        // events, without repeatedly traversing a tree that is being invalidated.
        synchronized(scrollMonitor) {
            while(lastScrollEventAt>0 && SystemClock.elapsedRealtime()-lastScrollEventAt<scrollQuietMs) {
                long now=SystemClock.elapsedRealtime();
                if(now-started>=500){scrollSettleMs=now-started;throw new IllegalStateException("READ_MOVING");}
                scrollMonitor.wait(Math.max(1,Math.min(started+500-now,lastScrollEventAt+scrollQuietMs-now)));
            }
        }
        scrollSettleMs=SystemClock.elapsedRealtime()-started;
        long revisionBefore = eventRevision.get();
        Display display = ((WindowManager)getSystemService(WINDOW_SERVICE)).getDefaultDisplay();
        Point size = new Point(); display.getRealSize(size);
        int rotation = display.getRotation();
        lastSnapshot = ""; lastNodes.clear();
        phase = "fresh-root";
        // Android invalidates its node cache on text/content/scroll/window events.
        // Clearing all windows on every read discards the upstream prefetch advantage.
        // Explicit cold-cache collection is available for diagnostics; target nodes are
        // still refreshed and revalidated immediately before every action.
        if (clearFrameworkCache) {
            phase = "cache-clear";
            if (!clearCache()) throw new IllegalStateException("CACHE_CLEAR_FAILED");
            phase = "fresh-root";
        }
        AccessibilityNodeInfo first = validationRoot();
        if (first == null) throw new IllegalStateException("NO_ACTIVE_WINDOW");
        int activeId; String app; Rect firstBounds = new Rect();
        try {
            if (!first.refresh()) throw new IllegalStateException("STALE_ACTIVE_ROOT");
            activeId = first.getWindowId(); app = NodeValues.string(first.getPackageName());
            first.getBoundsInScreen(firstBounds);
            // Refresh does not write back to AccessibilityCache. Start the
            // active-window batch without descendants from an earlier viewport.
            if (!clearFrameworkCache && Build.VERSION.SDK_INT >= 33 && !clearCachedSubtree(first))
                throw new IllegalStateException("CACHE_CLEAR_FAILED");
        } finally { first.recycle(); }
        long rootFinished = SystemClock.elapsedRealtime();
        rootFinishedAt = rootFinished;
        phase = "artemis-multi-window-tree";
        HierarchyDumper.DumpOptions options = new HierarchyDumper.DumpOptions();
        options.wantXml = false; options.wantTree = true;
        options.includeInvisible = includeInvisible;
        options.prefetchChildren = childPrefetch;
        options.activeWindowId = allWindows ? -1 : activeId;
        options.deadlineElapsedMs = started + 1500;
        JSONObject dump = HierarchyDumper.dump(this, options);
        treeFinishedAt = SystemClock.elapsedRealtime();
        // Do not issue further root refresh Binder calls after traversal expired.
        // This error is a read failure; an already dispatched gesture is never replayed.
        if (treeFinishedAt-started >= 1500) throw new IllegalStateException("READ_TIMEOUT");
        if (!dump.optBoolean("success")) throw new IllegalStateException("READ_FAILED");
        Object raw = dump.opt("tree");
        JSONArray hierarchy = raw instanceof JSONArray ? (JSONArray)raw : new JSONArray();
        if (raw instanceof JSONObject) hierarchy.put(raw);
        JSONArray windows = new JSONArray();
        boolean hasActive = false; JSONArray collectedRootBounds = null;
        for (int i = 0; i < hierarchy.length(); i++) {
            JSONObject node = hierarchy.getJSONObject(i);
            int wid = node.optInt("window_id", -1);
            node.put("windowId", wid); indexNodes(node);
            String kind = node.optString("window_type");
            int type = "application".equals(kind) ? 1 : "input_method".equals(kind) ? 2
                : "system".equals(kind) ? 3 : "accessibility_overlay".equals(kind) ? 4 : 5;
            windows.put(new JSONObject().put("id", wid).put("type", type).put("layer", node.optInt("window_layer")));
            if (wid == activeId && app.equals(node.optString("package"))) {
                hasActive = true; collectedRootBounds = node.optJSONArray("rawBounds");
            }
        }
        if (!hasActive) throw new IllegalStateException("WINDOW_CHANGED");
        long treeFinished = SystemClock.elapsedRealtime();
        treeFinishedAt = treeFinished;
        phase = "validate-root";
        AccessibilityNodeInfo last = validationRoot();
        if (last == null) throw new IllegalStateException("WINDOW_CHANGED");
        boolean same; Rect finalBounds = new Rect();
        try {
            same = last.refresh() && last.getWindowId() == activeId && app.equals(NodeValues.string(last.getPackageName()));
            if (same) last.getBoundsInScreen(finalBounds);
            if (same) {
                if (collectedRootBounds == null || collectedRootBounds.length() != 4) throw new IllegalStateException("READ_FAILED");
                Rect collectedBounds = new Rect(collectedRootBounds.getInt(0),collectedRootBounds.getInt(1),collectedRootBounds.getInt(2),collectedRootBounds.getInt(3));
                boolean consistent = firstBounds.equals(collectedBounds) && firstBounds.equals(finalBounds);
                rootGeometry = new JSONObject()
                    .put("before", new JSONArray(new int[]{firstBounds.left,firstBounds.top,firstBounds.right,firstBounds.bottom}))
                    .put("collected", collectedRootBounds)
                    .put("after", new JSONArray(new int[]{finalBounds.left,finalBounds.top,finalBounds.right,finalBounds.bottom}))
                    .put("consistent", consistent);
                if (!consistent) {
                    // A refreshed root and a cached/prefetched tree can disagree
                    // during window transforms. Invalidate this known subtree,
                    // never publish it as stable or clear every window by default.
                    boolean invalidated = false;
                    if (Build.VERSION.SDK_INT >= 33) invalidated = clearCachedSubtree(last);
                    rootGeometry.put("subtreeInvalidated", invalidated);
                    if (Build.VERSION.SDK_INT >= 33 && !invalidated) throw new IllegalStateException("CACHE_CLEAR_FAILED");
                    throw new IllegalStateException("READ_MOVING");
                }
            }
        }
        finally { last.recycle(); }
        if (!same) throw new IllegalStateException("WINDOW_CHANGED");
        Point finalSize = new Point(); display.getRealSize(finalSize);
        if (rotation != display.getRotation() || size.x != finalSize.x || size.y != finalSize.y
            || dump.optInt("width") != size.x || dump.optInt("height") != size.y)
            throw new IllegalStateException("DISPLAY_CHANGED");
        requireUnlocked();
        if (SystemClock.elapsedRealtime()-started >= 1500) throw new IllegalStateException("READ_TIMEOUT");
        lastSnapshot = instance + ":" + sequence.incrementAndGet();
        lastSnapshotAt = SystemClock.elapsedRealtime(); lastApp = app;
        return new JSONObject().put("actionsAvailable", true).put("ok", true).put("snapshotId", lastSnapshot)
            .put("collector", "artemis").put("visibilityModel", "ancestor-clipped").put("unlocked", true)
            .put("cachePolicy", clearFrameworkCache ? "explicit-clear" : Build.VERSION.SDK_INT >= 33 ? "active-subtree-batch" : "framework-events")
            .put("rootGeometry", rootGeometry)
            .put("eventRevisionBefore", revisionBefore).put("eventRevisionAfter", eventRevision.get())
            .put("capturedAtMs", System.currentTimeMillis()).put("captureStartedElapsedMs", started)
            .put("captureFinishedElapsedMs", SystemClock.elapsedRealtime()).put("appId", app).put("activeWindowId", activeId)
            .put("screen", new JSONObject().put("width", size.x).put("height", size.y).put("rotation", rotation))
            .put("collectorTimings", new JSONObject().put("rootMs", rootFinished-started).put("traversalMs", treeFinished-rootFinished)
                .put("validationMs", SystemClock.elapsedRealtime()-treeFinished).put("scrollSettleMs", scrollSettleMs))
            .put("treeComplete", !dump.optBoolean("truncated") && !dump.optBoolean("incomplete") && dump.optInt("skipped_invisible") == 0)
            .put("truncated", dump.optBoolean("truncated")).put("incomplete", dump.optBoolean("incomplete"))
            .put("treeScope", allWindows ? "all-interactive-windows" : "active-window-and-ime-with-occluders").put("collectorRevision", COLLECTOR_REVISION)
            .put("hierarchy", hierarchy).put("windows", windows).put("nodeCount", dump.optInt("node_count"));
    }
    private JSONObject action(JSONObject request) throws Exception {
        requireUnlocked();
        if (!lastSnapshot.equals(request.optString("snapshotId")) || SystemClock.elapsedRealtime()-lastSnapshotAt>5000)
            throw new IllegalStateException("STALE_ACTION_SNAPSHOT");
        AccessibilityNodeInfo root=validationRoot();
        if(root==null)throw new IllegalStateException("NO_ACTIVE_WINDOW");
        try {
            if(!root.refresh() || !lastApp.equals(NodeValues.string(root.getPackageName())))throw new IllegalStateException("APP_CHANGED");
            String type=request.getString("type");
            final boolean scrolling="scroll".equals(type);
            if("back".equals(type)) { requireActionBudget(); lastSnapshot=""; actionDispatched=true; if(!performGlobalAction(GLOBAL_ACTION_BACK)){actionDispatched=false;throw new IllegalStateException("BACK_REJECTED");} return new JSONObject().put("ok",true); }
            if("fill".equals(type)) {
                AccessibilityNodeInfo node=resolveTarget(request,root);
                try {
                    if (!node.isEditable()) throw new IllegalStateException("TARGET_NOT_EDITABLE");
                    boolean sensitive=request.optBoolean("sensitive",false);
                    if(node.isPassword()!=sensitive)throw new IllegalStateException("SENSITIVE_TARGET_MISMATCH");
                    String value=request.getString("text");if(value.length()>4000)throw new IllegalStateException("TEXT_TOO_LONG");
                    Bundle args=new Bundle();args.putCharSequence(AccessibilityNodeInfo.ACTION_ARGUMENT_SET_TEXT_CHARSEQUENCE,value);lastSnapshot="";
                    requireActionBudget(); actionDispatched=true;
                    if(!node.performAction(AccessibilityNodeInfo.ACTION_SET_TEXT,args))throw new IllegalStateException("SET_TEXT_REJECTED");
                    if(sensitive)return new JSONObject().put("ok",true).put("valueReadback","redacted");
                    // SET_TEXT is sent once. Read the same node until its value settles;
                    // placeholder text must use the same semantics as tree snapshots.
                    long deadline=SystemClock.elapsedRealtime()+1000;
                    while(SystemClock.elapsedRealtime()<deadline) {
                        if(!node.refresh() || node.getWindowId()!=root.getWindowId()
                            || !lastApp.equals(NodeValues.string(node.getPackageName()))
                            || !node.isEditable() || !node.isEnabled() || !node.isVisibleToUser() || node.isPassword())
                            throw new IllegalStateException("TEXT_NOT_CONFIRMED");
                        AccessibilityNodeInfo active=validationRoot();
                        boolean sameWindow=false;
                        if(active!=null)try { sameWindow=active.getWindowId()==root.getWindowId()
                            && lastApp.equals(NodeValues.string(active.getPackageName())); }
                        finally { active.recycle(); }
                        if(!sameWindow)throw new IllegalStateException("TEXT_NOT_CONFIRMED");
                        if(SystemClock.elapsedRealtime()<deadline && value.equals(NodeValues.textValue(node)))
                            return new JSONObject().put("ok",true);
                        SystemClock.sleep(Math.min(25,Math.max(0,deadline-SystemClock.elapsedRealtime())));
                    }
                    throw new IllegalStateException("TEXT_NOT_CONFIRMED");
                } finally {if(node!=null)node.recycle();}
            }
            Point size=new Point();((WindowManager)getSystemService(WINDOW_SERVICE)).getDefaultDisplay().getRealSize(size);
            float x=(float)request.getDouble("x"),y=(float)request.getDouble("y");
            float x2=(float)request.optDouble("x2",x),y2=(float)request.optDouble("y2",y);
            if(!Float.isFinite(x)||!Float.isFinite(y)||!Float.isFinite(x2)||!Float.isFinite(y2)||x<0||y<0||x>=size.x||y>=size.y||x2<0||y2<0||x2>=size.x||y2>=size.y)throw new IllegalStateException("INVALID_COORDINATE");
            if(!"tap".equals(type)&&!"swipe".equals(type)&&!scrolling&&!"pinch".equals(type)&&!"long_press".equals(type)&&!"double_tap".equals(type))throw new IllegalStateException("UNSUPPORTED_ACTION");
            float radius=0,scale=1;
            if("pinch".equals(type)){radius=(float)request.getDouble("radius");scale=(float)request.getDouble("scale");if(!Float.isFinite(radius)||!Float.isFinite(scale)||radius<10||scale<.25||scale>4||scale==1||x-radius<0||x+radius>=size.x)throw new IllegalStateException("INVALID_PINCH");}
            if (!"swipe".equals(type)) {
                AccessibilityNodeInfo target=resolveTarget(request,root);
                try {
                    Rect rect=new Rect(); target.getBoundsInScreen(rect);
                    if (!rect.contains((int)x,(int)y)) throw new IllegalStateException("TARGET_CHANGED");
                    if(scrolling&&(!target.isScrollable()||!rect.contains((int)x2,(int)y2)))throw new IllegalStateException("TARGET_CHANGED");
                    if("pinch".equals(type)&&(!rect.contains((int)(x-radius),(int)y)||!rect.contains((int)(x+radius),(int)y)))throw new IllegalStateException("TARGET_CHANGED");
                    if("tap".equals(type)&&target.isCheckable()){
                        // A scrolling parent can consume a pointer tap. Use this
                        // native control's click action once, with current window
                        // and checked-state proof; never retry a dispatched click.
                        JSONObject expected=lastNodes.get(request.getString("nativeId"));
                        if(target.getWindowId()!=root.getWindowId()||target.isChecked()!=expected.getBoolean("checked"))throw new IllegalStateException("TARGET_CHANGED");
                        requireActionBudget();lastSnapshot="";actionDispatched=true;
                        if(!target.performAction(AccessibilityNodeInfo.ACTION_CLICK))throw new IllegalStateException("CLICK_REJECTED");
                        return new JSONObject().put("ok",true);
                    }
                } finally { target.recycle(); }
            }
            Path stroke=new Path();stroke.moveTo(x,y);if("swipe".equals(type)||scrolling)stroke.lineTo(x2,y2);
            long duration="tap".equals(type)||"double_tap".equals(type)?50:Math.max(100,Math.min(3000,request.optLong("durationMs",700)));
            final GestureDescription.StrokeDescription movement=new GestureDescription.StrokeDescription(stroke,0,duration,scrolling);
            GestureDescription.Builder builder=new GestureDescription.Builder().addStroke(movement);
            Path settling=new Path();settling.moveTo(x2,y2);
            // Android omits MOVE events for a stationary stroke. ListView computes
            // velocity before consuming UP, so a hold alone retains fling velocity.
            // Finish with a two-pixel slow movement inside the same drag segment.
            // Both callbacks must complete; raw swipes keep their normal inertia.
            if(scrolling)settling.lineTo(x2+Math.signum(x-x2)*Math.min(2,Math.abs(x-x2)),y2+Math.signum(y-y2)*Math.min(2,Math.abs(y-y2)));
            final GestureDescription release=scrolling?new GestureDescription.Builder().addStroke(movement.continueStroke(settling,0,250,false)).build():null;
            if("pinch".equals(type)){
                float from=radius/Math.max(1,scale),to=from*scale;
                Path left=new Path();left.moveTo(x-from,y);left.lineTo(x-to,y);
                Path right=new Path();right.moveTo(x+from,y);right.lineTo(x+to,y);
                builder=new GestureDescription.Builder().addStroke(new GestureDescription.StrokeDescription(left,0,duration)).addStroke(new GestureDescription.StrokeDescription(right,0,duration));
            }
            if("double_tap".equals(type))builder.addStroke(new GestureDescription.StrokeDescription(stroke,130,50));
            CompletableFuture<String> completion=new CompletableFuture<>();lastSnapshot="";
            requireActionBudget();
            final GestureDescription gesture=builder.build();
            boolean posted=new Handler(Looper.getMainLooper()).post(()->{try {
                if(completion.isDone())return;
                if(activeService.get()!=this || runtimeGeneration.get()!=operationGeneration || SystemClock.elapsedRealtime()-operationStartedAt>=5000){completion.complete("rejected");return;}
                actionDispatched=true; boolean accepted=dispatchGesture(gesture,new GestureResultCallback(){
                @Override public void onCompleted(GestureDescription g){
                    if(!scrolling){completion.complete("completed");return;}
                    if(completion.isDone())return;
                    try {
                        if(!dispatchGesture(release,new GestureResultCallback(){
                            @Override public void onCompleted(GestureDescription held){completion.complete("completed");}
                            @Override public void onCancelled(GestureDescription held){completion.complete("cancelled");}
                        },null))completion.complete("unknown");
                    }catch(RuntimeException error){completion.complete("unknown");}
                }
                @Override public void onCancelled(GestureDescription g){completion.complete("cancelled");}
            },null);if(!accepted){actionDispatched=false;completion.complete("rejected");}
            } catch(RuntimeException error) { completion.complete("unknown"); }});
            if(!posted) completion.complete("rejected");
            String outcome;
            try { outcome = completion.get(4, TimeUnit.SECONDS); }
            catch (TimeoutException e) { completion.complete("unknown"); outcome = "unknown"; }
            return new JSONObject().put("ok", "completed".equals(outcome)).put("actionStatus", outcome)
                .put("dispatched", !"rejected".equals(outcome));
        } finally {root.recycle();}
    }
    @Override public void onAccessibilityEvent(AccessibilityEvent event) {
        eventRevision.incrementAndGet();
        if(event!=null && event.getEventType()==AccessibilityEvent.TYPE_VIEW_SCROLLED) {
            synchronized(scrollMonitor){lastScrollEventAt=SystemClock.elapsedRealtime();scrollMonitor.notifyAll();}
        }
        // Framework owns cache invalidation; no background collection.
    }
    @Override public void onInterrupt() {}
    private synchronized void stop() {
        activeService.compareAndSet(this, null);
        runtimeGeneration.incrementAndGet();
        DeviceEndpoint ownedEndpoint = endpoint; endpoint = null;
        if (ownedEndpoint != null) ownedEndpoint.close();
        // The admitted worker alone clears readBusy and its snapshot state.
        // Closing an endpoint cannot prove a native Binder call has returned.
        lastSnapshot="";
    }
    @Override public boolean onUnbind(Intent intent) { stop(); return super.onUnbind(intent); }
    @Override public void onDestroy() { stop(); super.onDestroy(); }
}
