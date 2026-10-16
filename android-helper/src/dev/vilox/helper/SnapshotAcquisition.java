package dev.vilox.helper;

/** Selects one coherent read; discarded partial trees never contribute nodes. */
final class SnapshotAcquisition {
    interface Clock { long now(); }
    interface Capture<T> { Sample<T> read() throws Exception; }
    static final class Sample<T> {
        final T value;
        final String context;
        final boolean incomplete, truncated;
        final long revisionBefore, revisionAfter;
        Sample(T value, String context, boolean incomplete, boolean truncated, long revisionBefore, long revisionAfter) {
            this.value = value; this.context = context; this.incomplete = incomplete; this.truncated = truncated;
            this.revisionBefore = revisionBefore; this.revisionAfter = revisionAfter;
        }
    }
    static <T> T collect(boolean complete, long deadline, Clock clock, Capture<T> capture) throws Exception {
        String context = null;
        while (true) {
            if (clock.now() >= deadline) throw new IllegalStateException("READ_TIMEOUT");
            Sample<T> sample = capture.read();
            if (clock.now() >= deadline) throw new IllegalStateException("READ_TIMEOUT");
            if (context != null && !context.equals(sample.context)) throw new IllegalStateException("READ_CONTEXT_CHANGED");
            context = sample.context;
            // A native event during a structurally partial full read is evidence
            // to acquire a new snapshot, not evidence that any missing node exists.
            // Stable partial reads and hard limits stay explicit. There is no sleep,
            // action retry, tree merge or new deadline per attempt.
            if (!complete || !sample.incomplete || sample.truncated || sample.revisionBefore == sample.revisionAfter) return sample.value;
        }
    }
}
