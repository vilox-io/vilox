package dev.vilox.helper;

import android.accessibilityservice.AccessibilityService;
import android.accessibilityservice.GestureDescription;
import android.graphics.Path;
import android.graphics.Point;
import android.graphics.Rect;
import android.os.Bundle;
import android.os.SystemClock;
import android.view.WindowManager;
import android.view.accessibility.AccessibilityNodeInfo;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.TimeoutException;
import org.json.JSONObject;

/** One authorized native input; completion and unknown outcomes are never replayed. */
final class NativeInput {
    private final TreeService service;
    private final SnapshotTargets targets;
    private final TreeService.Operation operation;
    NativeInput(TreeService service, SnapshotTargets targets, TreeService.Operation operation) { this.service = service; this.targets = targets; this.operation = operation; }
    private void dispatching() { operation.beforeInput(); service.observations.invalidate(); operation.dispatched = true; }
    private JSONObject completed() throws Exception { return receipt("completed"); }
    private JSONObject receipt(String status) throws Exception { return new JSONObject().put("ok", status.equals("completed")).put("actionStatus", status).put("dispatched", operation.dispatched); }
    JSONObject execute(JSONObject input) throws Exception {
        operation.beforeInput();
        if (targets == null) throw new IllegalStateException("STALE_ACTION_SNAPSHOT");
        targets.requireFresh(input);
        AccessibilityNodeInfo root = service.root(); if (root == null) throw new IllegalStateException("NO_ACTIVE_WINDOW");
        try {
            if (!root.refresh() || root.getWindowId() != targets.activeWindow || !targets.app.equals(DeviceObservation.characters(root.getPackageName()))) throw new IllegalStateException("APP_CHANGED");
            String type = input.getString("type");
            if (type.equals("back")) { dispatching(); if (!service.performGlobalAction(AccessibilityService.GLOBAL_ACTION_BACK)) { operation.dispatched = false; throw new IllegalStateException("BACK_REJECTED"); } return completed(); }
            if (type.equals("fill")) return fill(input, root);
            if (!type.equals("tap") && !type.equals("swipe") && !type.equals("scroll") && !type.equals("pinch") && !type.equals("long_press") && !type.equals("double_tap")) throw new IllegalStateException("UNSUPPORTED_ACTION");
            Point size = new Point(); ((WindowManager)service.getSystemService(TreeService.WINDOW_SERVICE)).getDefaultDisplay().getRealSize(size);
            float x = coordinate(input.getDouble("x"), size.x), y = coordinate(input.getDouble("y"), size.y);
            float toX = coordinate(input.optDouble("x2", x), size.x), toY = coordinate(input.optDouble("y2", y), size.y);
            float radius = 0, scale = 1;
            if (type.equals("pinch")) {
                radius = (float)input.getDouble("radius"); scale = (float)input.getDouble("scale");
                if (!Float.isFinite(radius) || !Float.isFinite(scale) || radius < 10 || scale < .25 || scale > 4 || scale == 1 || x - radius < 0 || x + radius >= size.x) throw new IllegalStateException("INVALID_PINCH");
            }
            if (!type.equals("swipe")) {
                AccessibilityNodeInfo target = targets.resolve(service, root, input);
                try {
                    Rect rect = new Rect(); target.getBoundsInScreen(rect);
                    if (!rect.contains((int)x, (int)y) || type.equals("scroll") && (!target.isScrollable() || !rect.contains((int)toX, (int)toY)) || type.equals("pinch") && (!rect.contains((int)(x-radius), (int)y) || !rect.contains((int)(x+radius), (int)y))) throw new IllegalStateException("TARGET_CHANGED");
                    if (type.equals("tap") && target.isCheckable()) {
                        if (target.getWindowId() != root.getWindowId() || target.isChecked() != targets.checked(input.getString("nativeId"))) throw new IllegalStateException("TARGET_CHANGED");
                        dispatching(); if (!target.performAction(AccessibilityNodeInfo.ACTION_CLICK)) throw new IllegalStateException("CLICK_REJECTED"); return completed();
                    }
                } finally { target.recycle(); }
            }
            return gesture(type, x, y, toX, toY, radius, scale, input.optLong("durationMs", 700));
        } finally { root.recycle(); }
    }
    private static float coordinate(double value, int limit) { if (!Double.isFinite(value) || value < 0 || value >= limit) throw new IllegalStateException("INVALID_COORDINATE"); return (float)value; }
    static void requireTextCapacity(int payloadLength, int finalLength, int maxTextLength) {
        if (finalLength < payloadLength || finalLength < 0 || finalLength > 10000) throw new IllegalStateException("INVALID_FINAL_TEXT_LENGTH");
        if (maxTextLength >= 0 && finalLength > maxTextLength) throw new IllegalStateException("TEXT_LIMIT_EXCEEDED");
    }
    private JSONObject fill(JSONObject input, AccessibilityNodeInfo root) throws Exception {
        AccessibilityNodeInfo field = targets.resolve(service, root, input);
        try {
            if (!field.isEditable()) throw new IllegalStateException("TARGET_NOT_EDITABLE");
            boolean sensitive = input.optBoolean("sensitive"); if (field.isPassword() != sensitive) throw new IllegalStateException("SENSITIVE_TARGET_MISMATCH");
            String value = input.getString("text"); if (value.length() > 10000) throw new IllegalStateException("TEXT_TOO_LONG");
            Object intended = input.get("finalTextLength");
            if (!(intended instanceof Number) || ((Number)intended).doubleValue() != ((Number)intended).intValue()) throw new IllegalStateException("INVALID_FINAL_TEXT_LENGTH");
            int limit = field.getMaxTextLength();
            try { requireTextCapacity(value.length(), ((Number)intended).intValue(), limit); }
            catch (IllegalStateException failure) {
                JSONObject rejected = receipt("rejected").put("error", failure.getMessage());
                if (limit >= 0) rejected.put("maxTextLength", limit);
                return rejected;
            }
            Bundle args = new Bundle(); args.putCharSequence(AccessibilityNodeInfo.ACTION_ARGUMENT_SET_TEXT_CHARSEQUENCE, value);
            dispatching(); if (!field.performAction(AccessibilityNodeInfo.ACTION_SET_TEXT, args)) throw new IllegalStateException("SET_TEXT_REJECTED");
            if (sensitive) return completed().put("valueReadback", "redacted");
            long deadline = Math.min(operation.started + 5000, SystemClock.elapsedRealtime() + 1000);
            do {
                operation.requireCurrent();
                if (!field.refresh() || field.getWindowId() != targets.activeWindow || !targets.app.equals(DeviceObservation.characters(field.getPackageName())) || !field.isEditable() || !field.isEnabled() || !field.isVisibleToUser() || field.isPassword()) throw new IllegalStateException("TEXT_NOT_CONFIRMED");
                AccessibilityNodeInfo active = service.root();
                try { if (active == null || !active.refresh() || active.getWindowId() != targets.activeWindow || !targets.app.equals(DeviceObservation.characters(active.getPackageName()))) throw new IllegalStateException("TEXT_NOT_CONFIRMED"); }
                finally { if (active != null) active.recycle(); }
                if (SystemClock.elapsedRealtime() < deadline && value.equals(DeviceObservation.text(field))) return completed();
                long remaining = deadline - SystemClock.elapsedRealtime(); if (remaining > 0) SystemClock.sleep(Math.min(25, remaining));
            } while (SystemClock.elapsedRealtime() < deadline);
            throw new IllegalStateException("TEXT_NOT_CONFIRMED");
        } finally { field.recycle(); }
    }
    private static Path line(float x, float y, float toX, float toY) { Path path = new Path(); path.moveTo(x, y); if (x != toX || y != toY) path.lineTo(toX, toY); return path; }
    private JSONObject gesture(String type, float x, float y, float toX, float toY, float radius, float scale, long requested) throws Exception {
        boolean scroll = type.equals("scroll");
        long duration = type.equals("tap") || type.equals("double_tap") ? 50 : Math.max(100, Math.min(3000, requested));
        Path path = line(x, y, type.equals("swipe") || scroll ? toX : x, type.equals("swipe") || scroll ? toY : y);
        GestureDescription.StrokeDescription stroke = new GestureDescription.StrokeDescription(path, 0, duration, scroll);
        GestureDescription.Builder builder = new GestureDescription.Builder().addStroke(stroke);
        if (type.equals("double_tap")) builder.addStroke(new GestureDescription.StrokeDescription(path, 130, 50));
        if (type.equals("pinch")) {
            float from = radius / Math.max(1, scale), to = from * scale;
            builder = new GestureDescription.Builder().addStroke(new GestureDescription.StrokeDescription(line(x-from, y, x-to, y), 0, duration)).addStroke(new GestureDescription.StrokeDescription(line(x+from, y, x+to, y), 0, duration));
        }
        GestureDescription first = builder.build();
        GestureDescription release = scroll ? new GestureDescription.Builder().addStroke(stroke.continueStroke(line(toX, toY, toX + Math.signum(x-toX)*Math.min(2, Math.abs(x-toX)), toY + Math.signum(y-toY)*Math.min(2, Math.abs(y-toY))), 0, 250, false)).build() : null;
        CompletableFuture<String> outcome = new CompletableFuture<>();
        operation.beforeInput(); service.observations.invalidate(); operation.callbackStarted();
        boolean posted = service.main.post(() -> {
            try {
                if (outcome.isDone()) { operation.callbackFinished(); return; }
                operation.beforeInput(); operation.dispatched = true;
                AccessibilityService.GestureResultCallback finalCallback = new AccessibilityService.GestureResultCallback() {
                    @Override public void onCompleted(GestureDescription ignored) { outcome.complete("completed"); operation.callbackFinished(); }
                    @Override public void onCancelled(GestureDescription ignored) { outcome.complete("cancelled"); operation.callbackFinished(); }
                };
                AccessibilityService.GestureResultCallback callback = release == null ? finalCallback : new AccessibilityService.GestureResultCallback() {
                    @Override public void onCompleted(GestureDescription ignored) {
                        try { if (!service.dispatchGesture(release, finalCallback, null)) outcome.complete("unknown"); }
                        catch (RuntimeException error) { outcome.complete("unknown"); /* Unconfirmed native work retains ownership. */ }
                    }
                    @Override public void onCancelled(GestureDescription ignored) { outcome.complete("cancelled"); operation.callbackFinished(); }
                };
                if (!service.dispatchGesture(first, callback, null)) { operation.dispatched = false; outcome.complete("rejected"); operation.callbackFinished(); }
            } catch (RuntimeException error) {
                outcome.complete(operation.dispatched ? "unknown" : "rejected");
                if (!operation.dispatched) operation.callbackFinished();
            }
        });
        if (!posted) { outcome.complete("rejected"); operation.callbackFinished(); }
        String status;
        try { status = outcome.get(4, TimeUnit.SECONDS); }
        catch (TimeoutException error) { status = "unknown"; outcome.complete(status); }
        return receipt(status);
    }
}
