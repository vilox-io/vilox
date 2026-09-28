package dev.mtest.helper;

import android.accessibilityservice.AccessibilityService;
import android.accessibilityservice.AccessibilityServiceInfo;
import android.content.Intent;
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
import org.json.JSONArray;
import org.json.JSONObject;

/** Bounded local device service. Actions require the last fresh snapshot and an explicit target. */
public final class TreeService extends AccessibilityService {
    private volatile String lastSnapshot = "";
    private volatile long lastSnapshotAt;
    private volatile String lastApp = "";
    private volatile LocalServerSocket server;
    private volatile Thread listener;
    private final java.util.Set<LocalSocket> clients = ConcurrentHashMap.newKeySet();
    private ThreadPoolExecutor connections;
    private ScheduledExecutorService deadlines;
    private volatile boolean running;
    private volatile long generation;
    private final AtomicLong sequence = new AtomicLong();
    private final String instance = UUID.randomUUID().toString();
    private ThreadPoolExecutor reader;
    private final AtomicBoolean readBusy = new AtomicBoolean();
    private volatile String phase = "idle";
    private volatile long operationStartedAt;
    private volatile String lastFailurePhase = "";
    private volatile long lastOperationDurationMs;
    private JSONObject health() throws Exception {
        return new JSONObject().put("ok", true).put("collectorRevision", 6).put("instance", instance)
            .put("lastFailurePhase", lastFailurePhase).put("lastOperationDurationMs", lastOperationDurationMs)
            .put("connected", running).put("busy", readBusy.get()).put("phase", phase)
            .put("operationAgeMs", readBusy.get() ? SystemClock.elapsedRealtime()-operationStartedAt : 0);
    }

    @Override public synchronized void onServiceConnected() {
        if (running) return;
        AccessibilityServiceInfo info = getServiceInfo();
        info.eventTypes = AccessibilityEvent.TYPES_ALL_MASK;
        info.flags |= AccessibilityServiceInfo.FLAG_RETRIEVE_INTERACTIVE_WINDOWS
            | AccessibilityServiceInfo.FLAG_REPORT_VIEW_IDS;
        info.flags &= ~AccessibilityServiceInfo.FLAG_INCLUDE_NOT_IMPORTANT_VIEWS;
        setServiceInfo(info);
        reader = new ThreadPoolExecutor(1, 1, 30, TimeUnit.SECONDS, new ArrayBlockingQueue<>(1),
            r -> { Thread t = new Thread(r, "mtest-tree-reader"); t.setDaemon(true); return t; });
        connections = new ThreadPoolExecutor(2, 2, 30, TimeUnit.SECONDS, new SynchronousQueue<>(),
            r -> { Thread t = new Thread(r, "mtest-client"); t.setDaemon(true); return t; });
        deadlines = Executors.newSingleThreadScheduledExecutor(r -> { Thread t = new Thread(r, "mtest-client-deadline"); t.setDaemon(true); return t; });
        running = true;
        final long sessionGeneration = ++generation;
        final ThreadPoolExecutor sessionReader = reader;
        final ThreadPoolExecutor sessionConnections = connections;
        final ScheduledExecutorService sessionDeadlines = deadlines;
        listener = new Thread(() -> {
            LocalServerSocket local = null;
            try {
                local = new LocalServerSocket("mtest_a11y_v1");
                server = local;
                while (running && generation == sessionGeneration) {
                    LocalSocket client = local.accept();
                    clients.add(client);
                    try {
                        sessionConnections.execute(() -> {
                            ScheduledFuture<?> deadline = null;
                            try {
                                // A socket read/write must never retain the only health entrypoint.
                                deadline = sessionDeadlines.schedule(() -> { try { client.close(); } catch (Exception ignored) {} }, 6200, TimeUnit.MILLISECONDS);
                                serve(client, sessionReader);
                            } catch (Exception e) { Log.w("MTestCollector", "client_transport_failed:" + e.getClass().getSimpleName()); }
                            finally { if (deadline != null) deadline.cancel(false); try { client.close(); } catch (Exception ignored) {} clients.remove(client); }
                        });
                    } catch (RejectedExecutionException e) { clients.remove(client); try { client.close(); } catch (Exception ignored) {} }
                }
            } catch (Exception e) { if (running && generation == sessionGeneration) Log.w("MTestCollector", "listener_failed:" + e.getClass().getSimpleName()); }
            finally {
                try { if (local != null) local.close(); } catch (Exception ignored) {}
                sessionReader.shutdownNow();
                sessionConnections.shutdownNow();
                sessionDeadlines.shutdownNow();
                if (generation == sessionGeneration) running = false;
            }
        }, "mtest-tree-socket");
        listener.setDaemon(true); listener.start();
    }
    private void serve(LocalSocket client, ThreadPoolExecutor sessionReader) throws Exception {
        int uid = client.getPeerCredentials().getUid();
        if (uid != 0 && uid != 2000 && uid != Process.myUid()) return;
        client.setSoTimeout(6500);
        String requestId = "";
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
            String command = request.getString("command");
            if ("health".equals(command)) reply = health();
            else {
                if (!"snapshot".equals(command) && !"action".equals(command)) throw new IllegalStateException("UNSUPPORTED_COMMAND");
                if (!readBusy.compareAndSet(false, true)) throw new IllegalStateException("READ_BUSY");
                operationStartedAt = SystemClock.elapsedRealtime(); lastFailurePhase = ""; phase = command;
                Future<JSONObject> future;
                try {
                    future = sessionReader.submit(() -> {
                        try { return "snapshot".equals(command) ? snapshot() : action(request); }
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
        reply.put("protocol", 1).put("requestId", requestId).put("collectorRevision", 6).put("phase", phase).put("failurePhase", lastFailurePhase).put("operationDurationMs", lastOperationDurationMs).put("busy", readBusy.get());
        byte[] payload = (reply.toString() + "\n").getBytes(StandardCharsets.UTF_8);
        if (payload.length > 8 * 1024 * 1024) payload = (new JSONObject().put("protocol", 1).put("requestId", requestId).put("ok", false).put("error", "RESPONSE_TOO_LARGE") + "\n").getBytes(StandardCharsets.UTF_8);
        client.getOutputStream().write(payload); client.getOutputStream().flush();
    }
    private JSONObject snapshot() throws Exception {
        long started = SystemClock.elapsedRealtime();
        Display initialDisplay = ((WindowManager)getSystemService(WINDOW_SERVICE)).getDefaultDisplay();
        Point initialSize = new Point(); initialDisplay.getRealSize(initialSize);
        int initialRotation = initialDisplay.getRotation();
        lastSnapshot = "";
        phase = "fresh-root";
        if (Build.VERSION.SDK_INT >= 33 && !clearCache()) throw new IllegalStateException("CACHE_CLEAR_FAILED");
        AccessibilityNodeInfo first = Build.VERSION.SDK_INT >= 33
            ? getRootInActiveWindow(AccessibilityNodeInfo.FLAG_PREFETCH_DESCENDANTS_DEPTH_FIRST | AccessibilityNodeInfo.FLAG_PREFETCH_UNINTERRUPTIBLE)
            : getRootInActiveWindow();
        if (first == null) throw new IllegalStateException("NO_ACTIVE_WINDOW");
        if (Build.VERSION.SDK_INT < 33 && !first.refresh()) { first.recycle(); throw new IllegalStateException("STALE_ACTIVE_ROOT"); }
        long rootFinished = SystemClock.elapsedRealtime();
        int activeId = first.getWindowId(); String app = TreeSerializer.string(first.getPackageName());
        JSONArray hierarchy = new JSONArray(), windowsJson = new JSONArray();
        TreeSerializer serializer = new TreeSerializer(started + 1500, Build.VERSION.SDK_INT < 33);
        phase = "active-tree";
        // Only the active window is traversed. Other windows remain metadata; this
        // snapshot must never prove screen-wide absence of an element.
        try { hierarchy.put(serializer.node(first, "w" + activeId, 0)); }
        finally { first.recycle(); }
        long treeFinished = SystemClock.elapsedRealtime();
        phase = "window-metadata";
        List<AccessibilityWindowInfo> windows = getWindows();
        if (windows != null) for (AccessibilityWindowInfo window : windows) {
            try { windowsJson.put(new JSONObject().put("id", window.getId()).put("type", window.getType()).put("active", window.isActive()).put("focused", window.isFocused())); }
            finally { window.recycle(); }
        }
        if (SystemClock.elapsedRealtime()-started >= 1500) throw new IllegalStateException("READ_TIMEOUT");
        long windowsFinished = SystemClock.elapsedRealtime();
        phase = "validate-root";
        AccessibilityNodeInfo last = getRootInActiveWindow();
        if (last == null) throw new IllegalStateException("WINDOW_CHANGED");
        boolean same = last.refresh() && last.getWindowId() == activeId && app.equals(TreeSerializer.string(last.getPackageName()));
        last.recycle();
        if (!same) throw new IllegalStateException("WINDOW_CHANGED");
        Display display = ((WindowManager)getSystemService(WINDOW_SERVICE)).getDefaultDisplay();
        Point size = new Point(); display.getRealSize(size);
        if (initialRotation != display.getRotation() || initialSize.x != size.x || initialSize.y != size.y)
            throw new IllegalStateException("DISPLAY_CHANGED");
        if (SystemClock.elapsedRealtime()-started >= 1500) throw new IllegalStateException("READ_TIMEOUT");
        lastSnapshot = instance + ":" + sequence.incrementAndGet();lastSnapshotAt=SystemClock.elapsedRealtime();lastApp=app;
        return new JSONObject().put("actionsAvailable", true).put("ok", true).put("snapshotId", lastSnapshot)
            .put("capturedAtMs", System.currentTimeMillis()).put("captureStartedElapsedMs", started)
            .put("captureFinishedElapsedMs", SystemClock.elapsedRealtime()).put("appId", app).put("activeWindowId", activeId)
            .put("screen", new JSONObject().put("width", size.x).put("height", size.y).put("rotation", display.getRotation()))
            .put("collectorTimings", new JSONObject().put("rootMs", rootFinished-started).put("traversalMs", treeFinished-rootFinished)
                .put("windowsMs", windowsFinished-treeFinished).put("validationMs", SystemClock.elapsedRealtime()-windowsFinished))
            .put("treeComplete", false).put("treeScope", "active-window-important-nodes").put("collectorRevision", 6)
            .put("hierarchy", hierarchy).put("windows", windowsJson).put("nodeCount", serializer.count);
    }
    private JSONObject action(JSONObject request) throws Exception {
        if (!lastSnapshot.equals(request.optString("snapshotId")) || SystemClock.elapsedRealtime()-lastSnapshotAt>5000)
            throw new IllegalStateException("STALE_ACTION_SNAPSHOT");
        AccessibilityNodeInfo root=getRootInActiveWindow();
        if(root==null)throw new IllegalStateException("NO_ACTIVE_WINDOW");
        try {
            if(!root.refresh() || !lastApp.equals(TreeSerializer.string(root.getPackageName())))throw new IllegalStateException("APP_CHANGED");
            String type=request.getString("type");
            if("back".equals(type)) { lastSnapshot=""; if(!performGlobalAction(GLOBAL_ACTION_BACK))throw new IllegalStateException("BACK_REJECTED");return new JSONObject().put("ok",true); }
            if("fill".equals(type)) {
                String[] path=request.getString("nativeId").split("/");
                if(!path[0].equals("w"+root.getWindowId()))throw new IllegalStateException("WINDOW_CHANGED");
                AccessibilityNodeInfo node=AccessibilityNodeInfo.obtain(root);
                try {
                    for(int i=1;i<path.length;i++){int child=Integer.parseInt(path[i]);AccessibilityNodeInfo next=node.getChild(child);node.recycle();node=next;if(node==null)throw new IllegalStateException("TARGET_MISSING");}
                    if(!node.refresh())throw new IllegalStateException("TARGET_CHANGED");
                    Rect rect=new Rect();node.getBoundsInScreen(rect);
                    JSONArray b=request.getJSONArray("bounds");
                    if(!node.isEditable()||!node.isEnabled()||!node.isVisibleToUser()||node.isPassword()||Math.abs(rect.left-b.getInt(0))>4||Math.abs(rect.top-b.getInt(1))>4||Math.abs(rect.right-b.getInt(2))>4||Math.abs(rect.bottom-b.getInt(3))>4||!TreeSerializer.string(node.getViewIdResourceName()).equals(request.optString("resourceId")))throw new IllegalStateException("TARGET_CHANGED");
                    String value=request.getString("text");if(value.length()>4000)throw new IllegalStateException("TEXT_TOO_LONG");
                    Bundle args=new Bundle();args.putCharSequence(AccessibilityNodeInfo.ACTION_ARGUMENT_SET_TEXT_CHARSEQUENCE,value);lastSnapshot="";
                    if(!node.performAction(AccessibilityNodeInfo.ACTION_SET_TEXT,args))throw new IllegalStateException("SET_TEXT_REJECTED");
                    // SET_TEXT is sent once. Read the same node until its value settles;
                    // placeholder text must use the same semantics as tree snapshots.
                    long deadline=SystemClock.elapsedRealtime()+1000;
                    while(SystemClock.elapsedRealtime()<deadline) {
                        if(!node.refresh() || node.getWindowId()!=root.getWindowId()
                            || !lastApp.equals(TreeSerializer.string(node.getPackageName()))
                            || !node.isEditable() || !node.isEnabled() || !node.isVisibleToUser() || node.isPassword())
                            throw new IllegalStateException("TEXT_NOT_CONFIRMED");
                        AccessibilityNodeInfo active=getRootInActiveWindow();
                        boolean sameWindow=false;
                        if(active!=null)try { sameWindow=active.getWindowId()==root.getWindowId()
                            && lastApp.equals(TreeSerializer.string(active.getPackageName())); }
                        finally { active.recycle(); }
                        if(!sameWindow)throw new IllegalStateException("TEXT_NOT_CONFIRMED");
                        if(SystemClock.elapsedRealtime()<deadline && value.equals(TreeSerializer.textValue(node)))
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
            Path stroke=new Path();stroke.moveTo(x,y);if("swipe".equals(type))stroke.lineTo(x2,y2);
            long duration="tap".equals(type)||"double_tap".equals(type)?50:Math.max(100,Math.min(3000,request.optLong("durationMs",700)));
            GestureDescription.Builder builder=new GestureDescription.Builder().addStroke(new GestureDescription.StrokeDescription(stroke,0,duration));
            if("double_tap".equals(type))builder.addStroke(new GestureDescription.StrokeDescription(stroke,130,50));
            CompletableFuture<Boolean> completion=new CompletableFuture<>();lastSnapshot="";
            new Handler(Looper.getMainLooper()).post(()->{boolean accepted=dispatchGesture(builder.build(),new GestureResultCallback(){
                @Override public void onCompleted(GestureDescription g){completion.complete(true);}
                @Override public void onCancelled(GestureDescription g){completion.complete(false);}
            },null);if(!accepted)completion.complete(false);});
            if(!completion.get(4,TimeUnit.SECONDS))throw new IllegalStateException("GESTURE_CANCELLED");
            return new JSONObject().put("ok",true);
        } finally {root.recycle();}
    }
    @Override public void onAccessibilityEvent(AccessibilityEvent event) { /* No background collection. */ }
    @Override public void onInterrupt() {}
    private synchronized void stop() {
        running = false; generation++;
        for (LocalSocket client : clients) try { client.close(); } catch (Exception ignored) {}
        clients.clear();
        if (connections != null) connections.shutdownNow();
        if (deadlines != null) deadlines.shutdownNow();
        try { if (server != null) server.close(); } catch (Exception ignored) {}
        if (reader != null) reader.shutdownNow();
        server = null;
    }
    @Override public boolean onUnbind(Intent intent) { stop(); return super.onUnbind(intent); }
    @Override public void onDestroy() { stop(); super.onDestroy(); }
}
