package dev.vilox.helper;

import java.util.concurrent.CountDownLatch;
import java.util.concurrent.atomic.AtomicBoolean;

public final class RequestSettlementTest {
    private static void check(boolean value, String message) { if (!value) throw new AssertionError(message); }
    public static void main(String[] args) throws Exception {
        RequestSettlement state = new RequestSettlement(2);
        check(state.admit("running"), "first admission");
        check(state.fence("running").equals("pending"), "busy is not completion");
        check(!state.admit("running"), "no duplicate pending input");
        state.complete("running");
        check(state.fence("running").equals("settled"), "matching completion");
        check(!state.admit("running"), "no duplicate completed input");
        check(state.fence("late").equals("fenced"), "health may precede old request");
        check(!state.admit("late"), "late input must never dispatch");
        check(state.fence("late").equals("fenced"), "repeat fence remains proof");
        check(state.fence("lost").equals("fenced"), "second fence");
        check(state.fence("overflow").equals("unavailable"), "bounded capacity refuses proof");
        for (String id : new String[]{"a", "b", "c"}) { check(state.admit(id), "new input");state.complete(id); }
        check(!state.admit("late"), "completed-cache churn must never evict fences");
        check(state.fence("running").equals("unavailable"), "expired receipt cannot invent completion");
        RequestSettlement expired = new RequestSettlement(1);check(expired.admit("first"), "first");expired.complete("first");check(expired.admit("second"), "second");expired.complete("second");
        check(expired.fence("first").equals("fenced"), "expired receipt can only establish no-future-dispatch fence");
        for (int iteration=0; iteration<200; iteration++) {
            RequestSettlement race = new RequestSettlement();CountDownLatch start = new CountDownLatch(1);AtomicBoolean admitted = new AtomicBoolean();String[] proof = new String[1];
            Thread input = new Thread(() -> { try { start.await();admitted.set(race.admit("same")); } catch (InterruptedException error) { throw new AssertionError(error); } });
            Thread health = new Thread(() -> { try { start.await();proof[0]=race.fence("same"); } catch (InterruptedException error) { throw new AssertionError(error); } });
            input.start();health.start();start.countDown();input.join();health.join();
            check(admitted.get() ? proof[0].equals("pending") : proof[0].equals("fenced"), "admission/fence must be atomic");
        }
        System.out.println("RequestSettlement: contract checks and 200 admission/fence races passed");
    }
}
