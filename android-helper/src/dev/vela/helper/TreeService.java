package dev.vela.helper;

import android.accessibilityservice.AccessibilityService;
import android.accessibilityservice.AccessibilityServiceInfo;
import android.app.KeyguardManager;
import android.content.Intent;
import android.os.Build;
import android.os.Handler;
import android.os.Looper;
import android.os.PowerManager;
import android.os.SystemClock;
import android.view.accessibility.AccessibilityEvent;
import android.view.accessibility.AccessibilityNodeInfo;
import java.util.UUID;
import java.util.concurrent.*;
import java.util.concurrent.atomic.AtomicReference;
import org.json.JSONObject;

/** Vela's AccessibilityService composition root. Only public Android APIs are used. */
public final class TreeService extends AccessibilityService {
    private static final int COLLECTOR_REVISION = 35;
    private static final AtomicReference<TreeService> current = new AtomicReference<>();
    private static final AtomicReference<Operation> admitted = new AtomicReference<>();
    private static final ExecutorService worker = new ThreadPoolExecutor(1, 1, 30, TimeUnit.SECONDS,
        new SynchronousQueue<>(), task -> { Thread t = new Thread(task, "vela-native"); t.setDaemon(true); return t; });
    final String instance = UUID.randomUUID().toString();
    final Handler main = new Handler(Looper.getMainLooper());
    private final Runnable reconnect = this::relisten;
    final DeviceObservation observations = new DeviceObservation(this);
    private volatile DeviceEndpoint endpoint;
    private volatile boolean connected;
    private volatile Operation recent;
    private int endpointFailures;

    static int collectorRevision() { return COLLECTOR_REVISION; }
    static boolean isListening() { TreeService s = current.get(); return s != null && s.connected && s.endpoint != null && s.endpoint.isListening(); }
    boolean isCurrent() { return connected && current.get() == this; }
    static boolean busy() { return admitted.get() != null || ClipboardActivity.hasPending(); }

    static final class Operation {
        final TreeService owner;
        final long started = SystemClock.elapsedRealtime();
        volatile String phase, failure = "";
        volatile boolean dispatched, finished;
        volatile long duration;
        private int callbacks;
        Operation(TreeService owner, String command) { this.owner = owner; phase = command; }
        void requireCurrent() { if (!owner.isCurrent()) throw new IllegalStateException("SERVICE_DISCONNECTED"); }
        void beforeInput() { requireCurrent(); owner.requireUnlocked(); if (SystemClock.elapsedRealtime() - started >= 5000) throw new IllegalStateException("ACTION_DEADLINE_EXCEEDED"); }
        synchronized void callbackStarted() { callbacks++; }
        synchronized void callbackFinished() { if (callbacks <= 0) throw new IllegalStateException("NATIVE_CALLBACK_UNOWNED"); callbacks--; release(); }
        synchronized void finish() { finished = true; duration = SystemClock.elapsedRealtime() - started; phase = "idle"; release(); }
        private void release() { if (finished && callbacks == 0) admitted.compareAndSet(this, null); }
    }

    void requireUnlocked() {
        KeyguardManager keys = (KeyguardManager)getSystemService(KEYGUARD_SERVICE);
        PowerManager power = (PowerManager)getSystemService(POWER_SERVICE);
        if (keys == null || power == null || keys.isKeyguardLocked() || !power.isInteractive()) throw new IllegalStateException("DEVICE_LOCKED");
    }
    AccessibilityNodeInfo root() { return Build.VERSION.SDK_INT >= 33 ? getRootInActiveWindow(0) : getRootInActiveWindow(); }

    @Override protected void onServiceConnected() {
        TreeService prior = current.getAndSet(this);
        if (prior != null && prior != this) prior.disconnect();
        connected = true;
        AccessibilityServiceInfo settings = getServiceInfo();
        settings.eventTypes = AccessibilityEvent.TYPES_ALL_MASK;
        settings.flags |= AccessibilityServiceInfo.FLAG_REPORT_VIEW_IDS | AccessibilityServiceInfo.FLAG_RETRIEVE_INTERACTIVE_WINDOWS | AccessibilityServiceInfo.FLAG_INCLUDE_NOT_IMPORTANT_VIEWS;
        setServiceInfo(settings);
        listen();
    }
    private synchronized void listen() {
        if (!isCurrent() || endpoint != null) return;
        DeviceEndpoint created = new DeviceEndpoint("vela_a11y_v1", this::request, () -> {
            int failures = ++endpointFailures;
            if (isCurrent()) main.postDelayed(reconnect, Math.min(2000, 250L << Math.min(3, failures - 1)));
        });
        endpoint = created;
        created.start();
    }
    private synchronized void relisten() {
        if (!isCurrent()) return;
        DeviceEndpoint previous = endpoint;
        if (previous != null) previous.close();
        endpoint = null;
        listen();
    }
    private JSONObject health() throws Exception {
        Operation operation = admitted.get();
        if (operation == null) operation = recent;
        return new JSONObject().put("ok", true).put("connected", isListening())
            .put("screenshotBackend", Build.VERSION.SDK_INT >= 30 ? "accessibility" : "adb")
            .put("operationAgeMs", operation == null || operation.finished ? 0 : SystemClock.elapsedRealtime() - operation.started)
            .put("lastFailurePhase", operation == null ? "" : operation.failure)
            .put("lastOperationDurationMs", operation == null ? 0 : operation.duration)
            .put("collectorTimings", observations.timings());
    }
    private JSONObject request(JSONObject input) throws Exception {
        String id = input.optString("requestId"), command = input.optString("command");
        Operation operation = null;
        boolean submitted = false;
        JSONObject result;
        try {
            if (!isCurrent()) throw new IllegalStateException("SERVICE_DISCONNECTED");
            if (!(input.opt("protocol") instanceof Number) || input.getInt("protocol") != 1 || !(input.opt("requestId") instanceof String) || id.isEmpty() || id.length() > 128) throw new IllegalStateException("UNSUPPORTED_REQUEST");
            endpointFailures = 0;
            if (command.equals("health")) result = health();
            else {
                if (!command.equals("snapshot") && !command.equals("screenshot") && !command.equals("action") && !command.equals("clipboard") && !command.equals("permissions")) throw new IllegalStateException("UNSUPPORTED_COMMAND");
                if (ClipboardActivity.hasPending()) throw new IllegalStateException("CLIPBOARD_CLEANUP_PENDING");
                operation = new Operation(this, command);
                if (!admitted.compareAndSet(null, operation)) throw new IllegalStateException("READ_BUSY");
                recent = operation;
                Operation owned = operation;
                Future<JSONObject> pending;
                try { pending = worker.submit(() -> execute(input, owned)); submitted = true; }
                catch (RejectedExecutionException error) { owned.finish(); throw new IllegalStateException("READ_BUSY"); }
                try { result = pending.get(5500, TimeUnit.MILLISECONDS); }
                catch (TimeoutException error) { throw new IllegalStateException("READ_TIMEOUT"); }
                catch (ExecutionException error) { if (error.getCause() instanceof Exception) throw (Exception)error.getCause(); throw error; }
            }
        } catch (Exception error) { result = failure(error, command.equals("action") ? "ACTION_FAILED" : "READ_FAILED"); }
        if (command.equals("action") && !result.has("actionStatus")) {
            boolean unknown = submitted && operation != null && (!operation.finished || operation.dispatched);
            result.put("actionStatus", result.optBoolean("ok") ? "completed" : unknown ? "unknown" : "rejected").put("dispatched", unknown || result.optBoolean("ok"));
        }
        Operation active = admitted.get();
        Operation diagnostic = operation != null ? operation : recent;
        return result.put("protocol", 1).put("requestId", id).put("collectorRevision", COLLECTOR_REVISION).put("instance", instance)
            .put("busy", busy()).put("phase", active == null ? "idle" : active.phase)
            .put("failurePhase", diagnostic == null ? "" : diagnostic.failure).put("operationDurationMs", diagnostic == null ? 0 : diagnostic.duration);
    }
    private JSONObject execute(JSONObject input, Operation operation) throws Exception {
        try {
            operation.requireCurrent();
            observations.resetTimings();
            switch (input.getString("command")) {
                case "snapshot": return observations.collect(input, operation);
                case "screenshot": return observations.capture(operation);
                case "action": return new NativeInput(this, observations.targets(), operation).execute(input);
                case "permissions": return new JSONObject().put("ok", true).put("result", PermissionState.read(this, input));
                case "clipboard":
                    operation.beforeInput(); observations.invalidate(); operation.dispatched = true;
                    return new JSONObject().put("ok", true).put("result", ClipboardActivity.execute(this, input));
                default: throw new IllegalStateException("UNSUPPORTED_COMMAND");
            }
        } catch (Exception error) {
            operation.failure = operation.phase;
            JSONObject result = failure(error, input.optString("command").equals("action") ? "ACTION_FAILED" : "READ_FAILED");
            if (input.optString("command").equals("snapshot")) observations.diagnostics(result);
            return result;
        } finally {
            if (!isCurrent()) observations.invalidate();
            operation.finish();
        }
    }
    static JSONObject failure(Exception error, String otherwise) throws Exception {
        String code = error instanceof IllegalStateException ? error.getMessage() : otherwise;
        return new JSONObject().put("ok", false).put("error", code != null && code.matches("[A-Z0-9_]{1,80}") ? code : otherwise);
    }
    @Override public void onAccessibilityEvent(AccessibilityEvent event) { observations.event(event); }
    @Override public void onInterrupt() {}
    private synchronized void disconnect() {
        connected = false;
        current.compareAndSet(this, null);
        main.removeCallbacks(reconnect);
        DeviceEndpoint owned = endpoint; endpoint = null;
        if (owned != null) owned.close();
        // The native worker and its callbacks alone can relinquish operation ownership.
    }
    @Override public boolean onUnbind(Intent intent) { disconnect(); return super.onUnbind(intent); }
    @Override public void onDestroy() { disconnect(); super.onDestroy(); }
}
