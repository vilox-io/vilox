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
import android.net.LocalServerSocket;
import android.net.LocalSocket;
import android.net.LocalSocketAddress;
import android.os.Process;
import android.os.SystemClock;
import android.view.WindowManager;
import android.util.Log;
import android.view.Display;
import android.view.accessibility.AccessibilityEvent;
import android.view.accessibility.AccessibilityNodeInfo;
import android.view.accessibility.AccessibilityWindowInfo;
import java.io.ByteArrayOutputStream;
import java.nio.charset.StandardCharsets;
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
    private static final int COLLECTOR_REVISION = 26;
    private static final String SOCKET_NAME = "vela_a11y_v1";
    private static volatile boolean listening;
    private static final AtomicReference<TreeService> socketOwner = new AtomicReference<>();
    static boolean isListening() { return listening; }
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
    private volatile LocalServerSocket server;
    private volatile Thread listener;
    private final Handler lifecycle = new Handler(Looper.getMainLooper());
    private volatile int listenerFailures;
    private final java.util.Set<LocalSocket> clients = ConcurrentHashMap.newKeySet();
    private ThreadPoolExecutor connections;
    private ScheduledExecutorService deadlines;
    private volatile boolean running;
    private volatile long generation;
    private final AtomicLong sequence = new AtomicLong();
    private final AtomicLong eventRevision = new AtomicLong();
    private final String instance = UUID.randomUUID().toString();
    private ThreadPoolExecutor reader;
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
            .put("collectorTimings", collectorTimings())
            .put("lastFailurePhase", lastFailurePhase).put("lastOperationDurationMs", lastOperationDurationMs)
            .put("connected", running && listening).put("busy", readBusy.get()).put("phase", phase)
            .put("operationAgeMs", readBusy.get() ? SystemClock.elapsedRealtime()-operationStartedAt : 0);
    }

    @Override public void onServiceConnected() { startServer(); }
    private synchronized void startServer() {
        if (running) return;
        // UiAutomation can reconnect the accessibility service before the old
        // instance has released its abstract socket. Wait for the old listener.
        if (server != null) stop();
        TreeService previous = socketOwner.get();
        if (previous != null && previous != this) previous.stop();
        socketOwner.set(this);
        listening = false;
        AccessibilityServiceInfo info = getServiceInfo();
        info.eventTypes = AccessibilityEvent.TYPES_ALL_MASK;
        info.flags |= AccessibilityServiceInfo.FLAG_RETRIEVE_INTERACTIVE_WINDOWS
            | AccessibilityServiceInfo.FLAG_REPORT_VIEW_IDS;
        info.flags |= AccessibilityServiceInfo.FLAG_INCLUDE_NOT_IMPORTANT_VIEWS;
        setServiceInfo(info);
        reader = new ThreadPoolExecutor(1, 1, 30, TimeUnit.SECONDS, new ArrayBlockingQueue<>(1),
            r -> { Thread t = new Thread(r, "vela-tree-reader"); t.setDaemon(true); return t; });
        connections = new ThreadPoolExecutor(2, 2, 30, TimeUnit.SECONDS, new SynchronousQueue<>(),
            r -> { Thread t = new Thread(r, "vela-client"); t.setDaemon(true); return t; });
        deadlines = Executors.newSingleThreadScheduledExecutor(r -> { Thread t = new Thread(r, "vela-client-deadline"); t.setDaemon(true); return t; });
        running = true;
        final long sessionGeneration = ++generation;
        final ThreadPoolExecutor sessionReader = reader;
        final ThreadPoolExecutor sessionConnections = connections;
        final ScheduledExecutorService sessionDeadlines = deadlines;
        listener = new Thread(() -> {
            LocalServerSocket local = null;
            boolean failed = false;
            try {
                local = new LocalServerSocket(SOCKET_NAME);
                if (!running || generation != sessionGeneration || socketOwner.get() != this) return;
                server = local;
                listening = true;
                while (running && generation == sessionGeneration) {
                    LocalSocket client = local.accept();
                    listenerFailures = 0;
                    clients.add(client);
                    try {
                        sessionConnections.execute(() -> {
                            ScheduledFuture<?> deadline = null;
                            try {
                                // A socket read/write must never retain the only health entrypoint.
                                deadline = sessionDeadlines.schedule(() -> { try { client.close(); } catch (Exception ignored) {} }, 6200, TimeUnit.MILLISECONDS);
                                serve(client, sessionReader);
                            } catch (Exception e) { Log.w("VelaCollector", "client_transport_failed:" + e.getClass().getSimpleName()); }
                            finally { if (deadline != null) deadline.cancel(false); try { client.close(); } catch (Exception ignored) {} clients.remove(client); }
                        });
                    } catch (RejectedExecutionException e) { clients.remove(client); try { client.close(); } catch (Exception ignored) {} }
                }
            } catch (Exception e) {
                if (running && generation == sessionGeneration) {
                    failed = true;
                    Log.w("VelaCollector", "listener_failed", e);
                }
            }
            finally {
                try { if (local != null) local.close(); } catch (Exception ignored) {}
                if (server == local) server = null;
                sessionReader.shutdownNow();
                sessionConnections.shutdownNow();
                sessionDeadlines.shutdownNow();
                if (generation == sessionGeneration) {
                    for (LocalSocket client : clients) try { client.close(); } catch (Exception ignored) {}
                    clients.clear();
                    running = false;
                    if (socketOwner.get() == this) listening = false;
                    if (failed) {
                        int failures = ++listenerFailures;
                        long delay = Math.min(2000L, 250L << Math.min(failures - 1, 3));
                        lifecycle.postDelayed(() -> {
                            if (generation == sessionGeneration && !running && getServiceInfo() != null) startServer();
                        }, delay);
                    }
                }
            }
        }, "vela-tree-socket");
        listener.setDaemon(true); listener.start();
    }
    private void serve(LocalSocket client, ThreadPoolExecutor sessionReader) throws Exception {
        int uid = client.getPeerCredentials().getUid();
        if (uid != 0 && uid != 2000 && uid != Process.myUid()) return;
        client.setSoTimeout(6500);
        String requestId = "";
        String requestedCommand = "";
        boolean ownsOperation = false;
        JSONObject reply;
        try {
            ByteArrayOutputStream input = new ByteArrayOutputStream();
            int c;
            while ((c = client.getInputStream().read()) != -1 && c != '\n') {
                if (input.size() >= 32768) throw new IllegalArgumentException("REQUEST_TOO_LARGE");
                input.write(c);
            }
            if (c == -1) throw new IllegalArgumentException("INCOMPLETE_REQUEST");
            JSONObject request = new JSONObject(input.toString("UTF-8"));
            requestId = request.getString("requestId");
            if (requestId.length() > 128 || request.getInt("protocol") != 1)
                throw new IllegalArgumentException("UNSUPPORTED_REQUEST");
            String command = request.getString("command"); requestedCommand = command;
            if ("health".equals(command)) reply = health();
            else {
                if (!"snapshot".equals(command) && !"action".equals(command)) throw new IllegalStateException("UNSUPPORTED_COMMAND");
                if (!readBusy.compareAndSet(false, true)) throw new IllegalStateException("READ_BUSY");
                ownsOperation = true; actionDispatched = false;
                operationStartedAt = SystemClock.elapsedRealtime(); lastFailurePhase = ""; phase = command;
                snapshotStartedAt = 0; rootFinishedAt = 0; treeFinishedAt = 0;
                rootGeometry = null;
                Future<JSONObject> future;
                try {
                    future = sessionReader.submit(() -> {
                        try {
                            if ("snapshot".equals(command)) {
                                JSONObject result;
                                try { result = snapshot(request.optBoolean("clearCache", false), request.optString("scope", "active").equals("all"), request.optBoolean("includeInvisible", false), request.optBoolean("childPrefetch", true), request.optInt("scrollQuietMs", 100)); }
                                catch (Exception e) {
                                    lastFailurePhase = phase;
                                    result = new JSONObject().put("ok", false)
                                        .put("error", e instanceof IllegalStateException ? e.getMessage() : "READ_FAILED");
                                }
                                if (rootGeometry != null) result.put("rootGeometry", rootGeometry);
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
                        finally { lastOperationDurationMs = SystemClock.elapsedRealtime()-operationStartedAt; phase = "idle"; readBusy.set(false); }
                    });
                } catch (RejectedExecutionException e) { phase = "idle"; readBusy.set(false); throw e; }
                try { reply = future.get(5500, TimeUnit.MILLISECONDS); }
                catch (TimeoutException e) { throw new IllegalStateException("READ_TIMEOUT"); }
                catch (ExecutionException e) { if (e.getCause() instanceof IllegalStateException) throw (IllegalStateException)e.getCause(); throw e; }
                // Keep ownership until the worker actually exits. Never replay a timed-out action.
            }
        } catch (RejectedExecutionException e) { reply = new JSONObject().put("ok", false).put("error", "READ_BUSY"); }
        catch (Exception e) { reply = new JSONObject().put("ok", false).put("error", e instanceof IllegalStateException ? e.getMessage() : "READ_FAILED"); }
        if ("action".equals(requestedCommand) && !reply.has("actionStatus")) {
            boolean dispatched = ownsOperation && (actionDispatched || "READ_TIMEOUT".equals(reply.optString("error")));
            reply.put("actionStatus", reply.optBoolean("ok") ? "completed" : dispatched ? "unknown" : "rejected")
                .put("dispatched", dispatched);
        }
        reply.put("protocol", 1).put("requestId", requestId).put("collectorRevision", COLLECTOR_REVISION).put("phase", phase).put("failurePhase", lastFailurePhase).put("operationDurationMs", lastOperationDurationMs).put("busy", readBusy.get());
        byte[] payload = (reply.toString() + "\n").getBytes(StandardCharsets.UTF_8);
        if (payload.length > 8 * 1024 * 1024) payload = (new JSONObject().put("protocol", 1).put("requestId", requestId).put("ok", false).put("error", "RESPONSE_TOO_LARGE") + "\n").getBytes(StandardCharsets.UTF_8);
        client.getOutputStream().write(payload); client.getOutputStream().flush();
    }
    private void requireUnlocked() {
        KeyguardManager keyguard = (KeyguardManager)getSystemService(KEYGUARD_SERVICE);
        PowerManager power = (PowerManager)getSystemService(POWER_SERVICE);
        if (keyguard == null || power == null || keyguard.isKeyguardLocked() || !power.isInteractive())
            throw new IllegalStateException("DEVICE_LOCKED");
    }
    private void requireActionBudget() {
        if(SystemClock.elapsedRealtime()-operationStartedAt>=5000)
            throw new IllegalStateException("ACTION_DEADLINE_EXCEEDED");
    }
    private AccessibilityNodeInfo validationRoot() {
        // Root validation must not launch an asynchronous prefetch whose older
        // viewport result can satisfy the next refresh in the app process.
        return Build.VERSION.SDK_INT >= 33 ? getRootInActiveWindow(0) : getRootInActiveWindow();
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
            if(x<0||y<0||x>=size.x||y>=size.y||x2<0||y2<0||x2>=size.x||y2>=size.y)throw new IllegalStateException("INVALID_COORDINATE");
            if(!"tap".equals(type)&&!"swipe".equals(type)&&!"long_press".equals(type)&&!"double_tap".equals(type))throw new IllegalStateException("UNSUPPORTED_ACTION");
            if (!"swipe".equals(type)) {
                AccessibilityNodeInfo target=resolveTarget(request,root);
                try {
                    Rect rect=new Rect(); target.getBoundsInScreen(rect);
                    if (!rect.contains((int)x,(int)y)) throw new IllegalStateException("TARGET_CHANGED");
                } finally { target.recycle(); }
            }
            Path stroke=new Path();stroke.moveTo(x,y);if("swipe".equals(type))stroke.lineTo(x2,y2);
            long duration="tap".equals(type)||"double_tap".equals(type)?50:Math.max(100,Math.min(3000,request.optLong("durationMs",700)));
            GestureDescription.Builder builder=new GestureDescription.Builder().addStroke(new GestureDescription.StrokeDescription(stroke,0,duration));
            if("double_tap".equals(type))builder.addStroke(new GestureDescription.StrokeDescription(stroke,130,50));
            CompletableFuture<String> completion=new CompletableFuture<>();lastSnapshot="";
            requireActionBudget();
            boolean posted=new Handler(Looper.getMainLooper()).post(()->{try {
                if(completion.isDone())return;
                if(SystemClock.elapsedRealtime()-operationStartedAt>=5000){completion.complete("rejected");return;}
                actionDispatched=true; boolean accepted=dispatchGesture(builder.build(),new GestureResultCallback(){
                @Override public void onCompleted(GestureDescription g){completion.complete("completed");}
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
        boolean owned = socketOwner.compareAndSet(this, null);
        if (owned) listening = false;
        running = false; generation++;
        // Closing a LocalServerSocket from another thread does not reliably wake
        // a blocked accept() on every Android build. Wake it before closing and
        // wait until its FD releases the abstract name before a new bind.
        if (owned && server != null) {
            try (LocalSocket wake = new LocalSocket()) {
                wake.connect(new LocalSocketAddress(SOCKET_NAME, LocalSocketAddress.Namespace.ABSTRACT));
            } catch (Exception ignored) {}
        }
        for (LocalSocket client : clients) try { client.close(); } catch (Exception ignored) {}
        clients.clear();
        if (connections != null) connections.shutdownNow();
        if (deadlines != null) deadlines.shutdownNow();
        try { if (server != null) server.close(); } catch (Exception ignored) {}
        if (reader != null) reader.shutdownNow();
        server = null;
        if (listener != null && listener != Thread.currentThread()) {
            try { listener.join(1000); } catch (InterruptedException e) { Thread.currentThread().interrupt(); }
        }
        listener = null;
    }
    @Override public boolean onUnbind(Intent intent) { stop(); return super.onUnbind(intent); }
    @Override public void onDestroy() { stop(); super.onDestroy(); }
}
