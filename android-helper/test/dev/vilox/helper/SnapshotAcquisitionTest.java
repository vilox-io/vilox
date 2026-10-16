package dev.vilox.helper;

import java.util.Arrays;
import java.util.List;

/** JVM tests exercise the production acquisition loop with native-style reads. */
public final class SnapshotAcquisitionTest {
    private static int checks;
    private static final class Clock implements SnapshotAcquisition.Clock {
        long time;
        public long now() { return time; }
    }
    private static void check(boolean value, String message) { if (!value) throw new AssertionError(message); checks++; }
    private static SnapshotAcquisition.Sample<List<String>> sample(List<String> nodes, String context, boolean incomplete, boolean truncated, long before, long after) {
        return new SnapshotAcquisition.Sample<>(nodes, context, incomplete, truncated, before, after);
    }
    private static void fails(String code, RunnableChecked work) throws Exception {
        try { work.run(); throw new AssertionError("Expected " + code); }
        catch (IllegalStateException error) { check(code.equals(error.getMessage()), "Wrong error: " + error.getMessage()); }
    }
    interface RunnableChecked { void run() throws Exception; }
    public static void main(String[] args) throws Exception {
        Clock clock = new Clock(); int[] reads = {0};
        List<String> complete = Arrays.asList("query"), partial = Arrays.asList("old-control");
        List<String> result = SnapshotAcquisition.collect(true, 1500, clock, () -> { reads[0]++; clock.time += 64; return sample(complete,"app:1:1080:2400:0",false,false,1,2); });
        check(reads[0] == 1 && result == complete, "Complete read must not add latency when events arrive");

        clock.time = 0; reads[0] = 0;
        result = SnapshotAcquisition.collect(true, 1500, clock, () -> {
            clock.time += 64; reads[0]++;
            return reads[0] == 1 ? sample(partial,"app:1:1080:2400:0",true,false,61785,61786) : sample(complete,"app:1:1080:2400:0",false,false,61786,61786);
        });
        check(reads[0] == 2 && clock.time == 128, "A moving partial tree must reacquire within the original budget");
        check(result == complete && !result.contains("old-control"), "Do not merge nodes from discarded partial trees");

        for (boolean full : new boolean[]{true,false}) {
            clock.time = 0; reads[0] = 0;
            result = SnapshotAcquisition.collect(full, 1500, clock, () -> { reads[0]++; clock.time += 64; return sample(partial,"app:1",true,false,10,full?10:11); });
            check(reads[0] == 1 && result == partial, "Stable partial or positive-only reads must not retry");
        }
        clock.time = 0; reads[0] = 0;
        result = SnapshotAcquisition.collect(true, 1500, clock, () -> { reads[0]++; clock.time += 64; return sample(partial,"app:1",true,true,10,11); });
        check(reads[0] == 1 && result == partial, "A hard collection limit must remain visible");

        clock.time = 0; reads[0] = 0;
        result = SnapshotAcquisition.collect(true, 1500, clock, () -> { clock.time += 64; reads[0]++; return sample(partial,"app:1",true,false,10,reads[0]==1?11:10); });
        check(reads[0] == 2 && result == partial, "Stable incompleteness after motion must stop without becoming complete");

        clock.time = 0; reads[0] = 0;
        fails("READ_TIMEOUT", () -> SnapshotAcquisition.collect(true, 1500, clock, () -> {
            reads[0]++; clock.time = Math.min(1500, clock.time + 600); return sample(partial,"app:1",true,false,reads[0],reads[0]+1);
        }));
        check(reads[0] == 3 && clock.time == 1500, "Repeated motion must not reset or extend the deadline");
        clock.time = 0; reads[0] = 0;
        fails("READ_TIMEOUT", () -> SnapshotAcquisition.collect(true, 1500, clock, () -> { reads[0]++; clock.time = 1500; return sample(complete,"app:1",false,false,1,1); }));
        check(reads[0] == 1, "A late complete result is not publishable");
        clock.time = 1500; reads[0] = 0;
        fails("READ_TIMEOUT", () -> SnapshotAcquisition.collect(true, 1500, clock, () -> { reads[0]++; return sample(complete,"app:1",false,false,1,1); }));
        check(reads[0] == 0, "Expired budget must not start a native read");

        for (String changed : new String[]{"other:1:1080:2400:0","app:2:1080:2400:0","app:1:2400:1080:1"}) {
            clock.time = 0; reads[0] = 0;
            fails("READ_CONTEXT_CHANGED", () -> SnapshotAcquisition.collect(true, 1500, clock, () -> {
                reads[0]++; clock.time += 64; return reads[0]==1 ? sample(partial,"app:1:1080:2400:0",true,false,1,2) : sample(complete,changed,false,false,2,2);
            }));
            check(reads[0] == 2, "Foreign App, window or display must not be acquired under the original scope");
        }
        clock.time = 0; reads[0] = 0;
        fails("DEVICE_LOCKED", () -> SnapshotAcquisition.collect(true,1500,clock,() -> { reads[0]++; throw new IllegalStateException("DEVICE_LOCKED"); }));
        check(reads[0] == 1, "An explicit native failure must not be retried");
        System.out.println("SnapshotAcquisition: " + checks + " checks passed");
    }
}
