package dev.vilox.mobile

/** Both contacts of a double tap belong to one admitted operation and target. */
internal fun pointerPress(sequence: InputSequence, x: Float, y: Float, doubleTap: Boolean,
    holdMs: Long, now: () -> Long, wait: (Long) -> Unit): Boolean {
    fun contact(): Boolean {
        val down = now()
        if (!sequence.send(NativeEvent("touch", "down", x = x, y = y, down = down))) return false
        if (holdMs > 0) wait(holdMs)
        return sequence.send(NativeEvent("touch", "up", x = x, y = y, down = down))
    }
    if (!contact()) return false
    if (!doubleTap) return true
    // Gesture timing, not a readiness delay: keep the second contact within
    // Android's double-tap window while avoiding an overlapping contact.
    wait(100)
    return contact()
}
