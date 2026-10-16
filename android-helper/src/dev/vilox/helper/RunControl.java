package dev.vilox.helper;

import android.content.Context;
import android.os.SystemClock;
import android.util.AtomicFile;
import java.io.File;
import java.io.FileOutputStream;
import java.nio.charset.StandardCharsets;
import java.util.UUID;
import org.json.JSONArray;
import org.json.JSONObject;

/** Sanitized bounded history never grants input or reconstructs an unknown result. */
final class RunControl {
    final String boot = UUID.randomUUID().toString();
    final RunSession session = new RunSession(SystemClock::elapsedRealtime);
    private final AtomicFile file;
    private JSONArray history = new JSONArray();
    private boolean historyFailed;
    private final java.util.Set<String> external = new java.util.HashSet<>();
    synchronized boolean externalBusy() { return !external.isEmpty(); }
    RunControl(Context context) {
        file = new AtomicFile(new File(context.getFilesDir(), "run-history.json"));
        try { history = new JSONArray(new String(file.readFully(), StandardCharsets.UTF_8)); } catch (java.io.FileNotFoundException absent) {} catch (Exception e) { historyFailed = true; }
        session.block(context.getSharedPreferences("run", 0).getBoolean("disabled", false));
        record("runtime_started", "", "", false);
    }
    synchronized void record(String event, String request, String phase, boolean dispatched) {
        try {
            JSONObject row = new JSONObject().put("at", System.currentTimeMillis()).put("boot", boot).put("event", event).put("requestId", request).put("phase", phase).put("dispatched", dispatched);
            JSONArray next = new JSONArray(); for (int i = Math.max(0, history.length() - 127); i < history.length(); i++) next.put(history.get(i)); next.put(row); history = next;
            FileOutputStream output = null;
            try { output = file.startWrite(); output.write(history.toString().getBytes(StandardCharsets.UTF_8)); file.finishWrite(output); }
            catch (Exception error) { if (output != null) file.failWrite(output); historyFailed = true; }
        } catch (Exception error) { historyFailed = true; }
    }
    synchronized JSONObject status(boolean busy) throws Exception {
        return new JSONObject().put("protocol", 1).put("nativeBootId", boot).put("state", session.state()).put("sessionId", session.session()).put("leaseEpoch", session.epoch()).put("peer", session.peer()).put("task", session.task()).put("appId", session.app()).put("taskPhase", session.phase()).put("lastSeenAgeMs", session.age()).put("blocked", session.blocked()).put("nativeQuiescent", !busy).put("historyAvailable", !historyFailed);
    }
    JSONObject request(JSONObject input, boolean busy) throws Exception {
        String operation = input.getString("operation");
        if (operation.equals("bind")) { String id = bounded(input, "sessionId", 128), peer = bounded(input, "peer", 128); session.bind(id, peer, busy); record("session_bound", id, "connected", false); }
        else if (operation.equals("renew")) session.renew(input.getString("sessionId"), input.getLong("leaseEpoch"));
        else if (operation.equals("task")) { session.task(input.getString("sessionId"), input.getLong("leaseEpoch"), bounded(input, "title", 200), bounded(input, "appId", 160), bounded(input, "phase", 80)); record("task_phase", input.getString("sessionId"), input.getString("phase"), false); }
        else if (operation.equals("release")) { session.release(input.getString("sessionId"), input.getLong("leaseEpoch"), busy); record("session_released", input.getString("sessionId"), "closed", false); }
        else if (operation.equals("external.begin")) { synchronized(this) { require(input); if (busy || !external.isEmpty()) throw new IllegalStateException("NATIVE_WORK_PENDING"); external.add(bounded(input,"externalId",128)); record("external_input_admitted",input.getString("externalId"),"adb",false); } }
        else if (operation.equals("external.end")) { synchronized(this) { if (!boot.equals(input.optString("nativeBootId")) || !session.session().equals(input.optString("sessionId")) || session.epoch()!=input.getLong("leaseEpoch") || !external.remove(input.getString("externalId"))) throw new IllegalStateException("EXTERNAL_INPUT_IDENTITY_CHANGED");record("external_input_settled",input.getString("externalId"),"adb",true); } }
        else if (operation.equals("history")) { synchronized(this) { return status(busy).put("history", history); } }
        else if (!operation.equals("status")) throw new IllegalStateException("RUN_CONTROL_UNSUPPORTED");
        return status(TreeService.busy());
    }
    private static String bounded(JSONObject input, String key, int max) throws Exception { String value = input.getString(key); if (value.isEmpty() || value.length() > max || value.indexOf('\0') >= 0) throw new IllegalStateException("RUN_CONTROL_INVALID"); return value; }
    void require(JSONObject input) throws Exception { if (!boot.equals(input.optString("nativeBootId"))) throw new IllegalStateException("RUN_INSTANCE_CHANGED"); session.require(input.getString("sessionId"), input.getLong("leaseEpoch")); }
    void localStop() { session.stop(); record("local_stop", session.session(), "stopping", false); }
    void localBlock(Context context, boolean block) { session.block(block); if (!context.getSharedPreferences("run", 0).edit().putBoolean("disabled", block).commit()) historyFailed = true; record(block ? "local_disabled" : "local_enabled", "", "", false); }
}
