package dev.mtest.helper;

import android.accessibilityservice.AccessibilityService;
import android.accessibilityservice.AccessibilityServiceInfo;
import android.content.Intent;
import android.graphics.Point;
import android.net.LocalServerSocket;
import android.net.LocalSocket;
import android.os.Process;
import android.os.SystemClock;
import android.view.WindowManager;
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
import org.json.JSONArray;
import org.json.JSONObject;

/** Read-only, bounded LocalSocket service; GoblinX service pattern, independently scoped protocol. */
public final class TreeService extends AccessibilityService {
    private volatile LocalServerSocket server;
    private volatile Thread listener;
    private volatile LocalSocket activeClient;
    private volatile boolean running;
    private volatile long generation;
    private final AtomicLong sequence = new AtomicLong();
    private final String instance = UUID.randomUUID().toString();
    private ThreadPoolExecutor reader;

    @Override public synchronized void onServiceConnected() {
        if (running) return;
        AccessibilityServiceInfo info = getServiceInfo();
        info.eventTypes = AccessibilityEvent.TYPES_ALL_MASK;
        info.flags |= AccessibilityServiceInfo.FLAG_RETRIEVE_INTERACTIVE_WINDOWS
            | AccessibilityServiceInfo.FLAG_REPORT_VIEW_IDS
            | AccessibilityServiceInfo.FLAG_INCLUDE_NOT_IMPORTANT_VIEWS;
        setServiceInfo(info);
        reader = new ThreadPoolExecutor(0, 1, 30, TimeUnit.SECONDS, new SynchronousQueue<>(),
            r -> { Thread t = new Thread(r, "mtest-tree-reader"); t.setDaemon(true); return t; });
        running = true;
        final long sessionGeneration = ++generation;
        final ThreadPoolExecutor sessionReader = reader;
        listener = new Thread(() -> {
            LocalServerSocket local = null;
            try {
                local = new LocalServerSocket("mtest_a11y_v1");
                server = local;
                while (running && generation == sessionGeneration) {
                    LocalSocket client = local.accept();
                    activeClient = client;
                    try { serve(client, sessionReader); } catch (Exception ignored) {} finally { client.close(); if (activeClient == client) activeClient = null; }
                }
            } catch (Exception ignored) { /* Unbind closes accept; no tree or credentials are logged. */ }
            finally {
                try { if (local != null) local.close(); } catch (Exception ignored) {}
                sessionReader.shutdownNow();
                if (generation == sessionGeneration) running = false;
            }
        }, "mtest-tree-socket");
        listener.setDaemon(true); listener.start();
    }
    private void serve(LocalSocket client, ThreadPoolExecutor sessionReader) throws Exception {
        int uid = client.getPeerCredentials().getUid();
        if (uid != 0 && uid != 2000 && uid != Process.myUid()) return;
        client.setSoTimeout(2000);
        String requestId = "";
        JSONObject reply;
        try {
            ByteArrayOutputStream input = new ByteArrayOutputStream();
            int c;
            while ((c = client.getInputStream().read()) != -1 && c != '\n') {
                if (input.size() >= 1024) throw new IllegalArgumentException("REQUEST_TOO_LARGE");
                input.write(c);
            }
            if (c == -1) throw new IllegalArgumentException("INCOMPLETE_REQUEST");
            JSONObject request = new JSONObject(input.toString("UTF-8"));
            requestId = request.getString("requestId");
            if (requestId.length() > 128 || request.getInt("protocol") != 1 || !"snapshot".equals(request.getString("command")))
                throw new IllegalArgumentException("UNSUPPORTED_REQUEST");
            Future<JSONObject> future = sessionReader.submit(this::snapshot);
            try { reply = future.get(1500, TimeUnit.MILLISECONDS); }
            catch (TimeoutException e) { throw new IllegalStateException("READ_TIMEOUT"); }
            // A wedged binder read stays the sole worker. Later requests return BUSY, never cached UI.
        } catch (RejectedExecutionException e) { reply = new JSONObject().put("ok", false).put("error", "READ_BUSY"); }
        catch (Exception e) { reply = new JSONObject().put("ok", false).put("error", e instanceof IllegalStateException ? e.getMessage() : "READ_FAILED"); }
        reply.put("protocol", 1).put("requestId", requestId);
        byte[] payload = (reply.toString() + "\n").getBytes(StandardCharsets.UTF_8);
        if (payload.length > 8 * 1024 * 1024) payload = (new JSONObject().put("protocol", 1).put("requestId", requestId).put("ok", false).put("error", "RESPONSE_TOO_LARGE") + "\n").getBytes(StandardCharsets.UTF_8);
        client.getOutputStream().write(payload); client.getOutputStream().flush();
    }
    private JSONObject snapshot() throws Exception {
        long started = SystemClock.elapsedRealtime();
        Display initialDisplay = ((WindowManager)getSystemService(WINDOW_SERVICE)).getDefaultDisplay();
        Point initialSize = new Point(); initialDisplay.getRealSize(initialSize);
        int initialRotation = initialDisplay.getRotation();
        AccessibilityNodeInfo first = getRootInActiveWindow();
        if (first == null) throw new IllegalStateException("NO_ACTIVE_WINDOW");
        if (!first.refresh()) { first.recycle(); throw new IllegalStateException("STALE_ACTIVE_ROOT"); }
        int activeId = first.getWindowId(); String app = TreeSerializer.string(first.getPackageName());
        JSONArray hierarchy = new JSONArray(), windowsJson = new JSONArray();
        TreeSerializer serializer = new TreeSerializer(started + 1500);
        // getWindows() can lag the active root during transitions. Always capture the
        // freshly resolved active root; other windows only supplement it.
        try { hierarchy.put(serializer.node(first, "w" + activeId, 0)); }
        finally { first.recycle(); }
        List<AccessibilityWindowInfo> windows = getWindows();
        if (windows != null) for (AccessibilityWindowInfo window : windows) {
            try {
                windowsJson.put(new JSONObject().put("id", window.getId()).put("type", window.getType()).put("active", window.isActive()).put("focused", window.isFocused()));
                if (window.getId() == activeId) continue;
                AccessibilityNodeInfo root = window.getRoot();
                if (root == null) continue;
                try { hierarchy.put(serializer.node(root, "w" + window.getId(), 0)); }
                finally { root.recycle(); }
            } finally { window.recycle(); }
        }
        if (hierarchy.length() == 0) {
            AccessibilityNodeInfo root = getRootInActiveWindow();
            if (root == null) throw new IllegalStateException("NO_ACTIVE_WINDOW");
            try { hierarchy.put(serializer.node(root, "w" + root.getWindowId(), 0)); }
            finally { root.recycle(); }
        }
        AccessibilityNodeInfo last = getRootInActiveWindow();
        if (last == null) throw new IllegalStateException("WINDOW_CHANGED");
        boolean same = last.refresh() && last.getWindowId() == activeId && app.equals(TreeSerializer.string(last.getPackageName()));
        last.recycle();
        if (!same) throw new IllegalStateException("WINDOW_CHANGED");
        Display display = ((WindowManager)getSystemService(WINDOW_SERVICE)).getDefaultDisplay();
        Point size = new Point(); display.getRealSize(size);
        if (initialRotation != display.getRotation() || initialSize.x != size.x || initialSize.y != size.y)
            throw new IllegalStateException("DISPLAY_CHANGED");
        return new JSONObject().put("ok", true).put("snapshotId", instance + ":" + sequence.incrementAndGet())
            .put("capturedAtMs", System.currentTimeMillis()).put("captureStartedElapsedMs", started)
            .put("captureFinishedElapsedMs", SystemClock.elapsedRealtime()).put("appId", app).put("activeWindowId", activeId)
            .put("screen", new JSONObject().put("width", size.x).put("height", size.y).put("rotation", display.getRotation()))
            .put("hierarchy", hierarchy).put("windows", windowsJson).put("nodeCount", serializer.count);
    }
    @Override public void onAccessibilityEvent(AccessibilityEvent event) { /* No background collection. */ }
    @Override public void onInterrupt() {}
    private synchronized void stop() {
        running = false; generation++;
        try { if (activeClient != null) activeClient.close(); } catch (Exception ignored) {}
        try { if (server != null) server.close(); } catch (Exception ignored) {}
        if (reader != null) reader.shutdownNow();
        server = null;
    }
    @Override public boolean onUnbind(Intent intent) { stop(); return super.onUnbind(intent); }
    @Override public void onDestroy() { stop(); super.onDestroy(); }
}
