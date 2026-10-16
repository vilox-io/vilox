package dev.vilox.helper;

import android.app.Activity;
import android.content.ClipData;
import android.content.ClipboardManager;
import android.content.Intent;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.widget.TextView;
import java.util.UUID;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.TimeoutException;
import java.util.concurrent.atomic.AtomicReference;
import org.json.JSONObject;

/** Android 10+ requires a focused App. This explicit operation never changes the IME. */
public final class ClipboardActivity extends Activity {
    private static final AtomicReference<Request> pending = new AtomicReference<>();
    static boolean hasPending() { return pending.get() != null; }
    private static final class Request {
        final String token = UUID.randomUUID().toString();
        final String operation;
        final String text;
        final CompletableFuture<JSONObject> result = new CompletableFuture<>();
        volatile ClipboardActivity activity;
        volatile boolean cancelled;
        JSONObject value;
        Exception error;
        Request(JSONObject input) throws Exception {
            operation = input.getString("operation");
            if (!"clipboard.read".equals(operation) && !"clipboard.write".equals(operation)) throw new IllegalArgumentException("CLIPBOARD_OPERATION_INVALID");
            text = input.optString("text", "");
            if (text.length() > 65536 || !input.optBoolean("foreground")) throw new IllegalArgumentException("CLIPBOARD_FOREGROUND_REQUIRED");
        }
    }
    static JSONObject execute(TreeService service, JSONObject input) throws Exception {
        Request request = new Request(input);
        if (!pending.compareAndSet(null, request)) throw new IllegalStateException("CLIPBOARD_BUSY");
        Handler main = new Handler(Looper.getMainLooper());
        main.post(() -> {
            try { service.startActivity(new Intent(service, ClipboardActivity.class)
                .putExtra("token", request.token).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK | Intent.FLAG_ACTIVITY_EXCLUDE_FROM_RECENTS)); }
            catch (Exception error) { pending.compareAndSet(request, null); request.result.completeExceptionally(error); }
        });
        try { return request.result.get(4, TimeUnit.SECONDS); }
        catch (TimeoutException timeout) {
            request.cancelled = true;
            main.post(() -> { if (request.activity != null) request.activity.finish(); });
            // A suppressed or late launch is still outstanding. Report unknown
            // without blocking the worker forever; health retains ownership until
            // onDestroy (or a confirmed launch exception) clears the request.
            throw new IllegalStateException("CLIPBOARD_OUTCOME_UNKNOWN");
        }
    }
    private Request request;
    private boolean executed;
    @Override public void onCreate(Bundle state) {
        super.onCreate(state);
        Request candidate = pending.get();
        if (candidate == null || !candidate.token.equals(getIntent().getStringExtra("token"))) { finish(); return; }
        request = candidate; request.activity = this;
        TextView message = new TextView(this); message.setText("Vilox clipboard operation"); message.setPadding(32, 64, 32, 32); setContentView(message);
        if (request.cancelled) finish();
    }
    @Override public void onWindowFocusChanged(boolean focused) {
        super.onWindowFocusChanged(focused);
        if (!focused || executed || request == null) return;
        executed = true;
        try {
            if (request.cancelled || !hasWindowFocus()) throw new IllegalStateException("CLIPBOARD_NOT_FOCUSED");
            ClipboardManager manager = (ClipboardManager)getSystemService(CLIPBOARD_SERVICE);
            if (manager == null) throw new IllegalStateException("CLIPBOARD_UNAVAILABLE");
            boolean write = "clipboard.write".equals(request.operation);
            if (write) manager.setPrimaryClip(ClipData.newPlainText("Vilox", request.text));
            ClipData data = manager.getPrimaryClip();
            if (data != null && (data.getItemCount() != 1 || data.getItemAt(0).getText() == null)) throw new IllegalStateException("CLIPBOARD_NOT_SINGLE_TEXT");
            String text = data == null ? "" : data.getItemAt(0).getText().toString();
            if (text.length() > 65536) throw new IllegalStateException("CLIPBOARD_TOO_LARGE");
            if (write && !text.equals(request.text)) throw new IllegalStateException("CLIPBOARD_READBACK_DIFFERENT");
            request.value = write ? new JSONObject().put("verified", true) : new JSONObject().put("text", text);
        } catch (Exception error) { request.error = error; }
        finally { finish(); }
    }
    @Override public void onDestroy() {
        super.onDestroy();
        if (request == null) return;
        pending.compareAndSet(request, null);
        if (request.error != null) request.result.completeExceptionally(request.error);
        else if (request.cancelled || request.value == null) request.result.completeExceptionally(new IllegalStateException("CLIPBOARD_OUTCOME_UNKNOWN"));
        else request.result.complete(request.value);
    }
}
