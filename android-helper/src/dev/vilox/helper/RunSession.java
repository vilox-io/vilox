package dev.vilox.helper;

import java.util.function.LongSupplier;

/** Input admission is independent of UI work and diagnostic retention. */
final class RunSession {
    private final LongSupplier clock;
    private String session = "", peer = "", task = "", app = "", phase = "idle";
    private long epoch, expires, lastSeen;
    private boolean blocked, stopped;
    RunSession(LongSupplier clock) { this.clock = clock; }
    synchronized long bind(String id, String peerName, boolean busy) {
        if (blocked) throw new IllegalStateException("RUN_DISABLED_LOCALLY");
        if (busy) throw new IllegalStateException("NATIVE_WORK_PENDING");
        if (!session.isEmpty() && !stopped && clock.getAsLong() < expires && !session.equals(id)) throw new IllegalStateException("RUN_OWNED");
        if (session.equals(id)) { require(id, epoch); return epoch; }
        session = id; peer = peerName; task = app = ""; phase = "connected"; stopped = false; epoch++;
        lastSeen = clock.getAsLong(); expires = lastSeen + 10000; return epoch;
    }
    synchronized void require(String id, long generation) {
        if (!session.equals(id) || generation != epoch) throw new IllegalStateException("RUN_SESSION_CHANGED");
        if (blocked || stopped) throw new IllegalStateException("RUN_STOPPED_LOCALLY");
        if (clock.getAsLong() >= expires) throw new IllegalStateException("RUN_CONNECTION_EXPIRED");
    }
    synchronized void renew(String id, long generation) { require(id, generation); lastSeen = clock.getAsLong(); expires = lastSeen + 10000; }
    synchronized void task(String id, long generation, String name, String packageName, String stage) { require(id, generation); task = name; app = packageName; phase = stage; }
    synchronized void release(String id, long generation, boolean busy) {
        if (!session.equals(id) || generation != epoch) throw new IllegalStateException("RUN_SESSION_CHANGED");
        if (busy) throw new IllegalStateException("NATIVE_WORK_PENDING");
        session = ""; expires = 0; phase = "closed";
    }
    synchronized void stop() { stopped = true; phase = "stopping"; }
    synchronized void block(boolean value) { blocked = value; if (value) stop(); }
    synchronized String state() { return blocked ? "disabled" : stopped ? "stopped" : session.isEmpty() ? "disconnected" : clock.getAsLong() >= expires ? "disconnected" : "connected"; }
    synchronized String session() { return session; }
    synchronized String peer() { return peer; }
    synchronized String task() { return task; }
    synchronized String app() { return app; }
    synchronized String phase() { return phase; }
    synchronized long epoch() { return epoch; }
    synchronized long age() { return lastSeen == 0 ? 0 : Math.max(0, clock.getAsLong() - lastSeen); }
    synchronized boolean blocked() { return blocked; }
}
