package dev.vilox.helper;

import java.util.HashSet;
import java.util.LinkedHashSet;
import java.util.Set;

/** Recovery protocol 1. A health fence and native admission share this lock.
 * Fences are never evicted: an old frame may arrive after a later health probe.
 * Completed receipts may expire, because fencing an already-completed request
 * still proves quiescence without reconstructing its business result. */
final class RequestSettlement {
    private final int capacity;
    private final Set<String> active = new HashSet<>(), fences = new HashSet<>();
    private final LinkedHashSet<String> completed = new LinkedHashSet<>();
    RequestSettlement() { this(256); }
    RequestSettlement(int capacity) { if (capacity < 1) throw new IllegalArgumentException(); this.capacity = capacity; }
    synchronized boolean admit(String requestId) {
        if (fences.contains(requestId) || completed.contains(requestId) || active.contains(requestId)) return false;
        active.add(requestId);return true;
    }
    synchronized void complete(String requestId) {
        if (!active.remove(requestId)) return;
        completed.add(requestId);
        while (completed.size() > capacity) completed.remove(completed.iterator().next());
    }
    synchronized String fence(String requestId) {
        if (active.contains(requestId)) return "pending";
        if (completed.contains(requestId)) return "settled";
        if (fences.contains(requestId)) return "fenced";
        if (fences.size() >= capacity) return "unavailable";
        fences.add(requestId);return "fenced";
    }
}
