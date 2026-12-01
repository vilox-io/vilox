package dev.vilox.mobile

import android.view.ViewConfiguration

internal data class PressCadenceFact(val phase: String, val time: Long, val firstUp: Long?,
    val maximumGap: Long, val failure: String? = null)

/** Both contacts of a double tap belong to one admitted operation and target. */
internal fun pointerPress(sequence: InputSequence, x: Float, y: Float, doubleTap: Boolean,
    holdMs: Long, now: () -> Long,
    doubleTapTimeoutMs: Long = ViewConfiguration.getDoubleTapTimeout().toLong(),
    tapLimitMs: Long = ViewConfiguration.getLongPressTimeout().toLong(),
    cadence: (PressCadenceFact) -> Unit = {}, wait: (Long) -> Unit): Boolean {
    var firstUp: Long? = null
    fun reject(phase: String, time: Long, code: String): Nothing {
        cadence(PressCadenceFact(phase, time, firstUp, doubleTapTimeoutMs, code))
        throw NativeActAbort(code)
    }
    fun contact(second: Boolean): Boolean {
        var down = 0L
        val proposed = NativeEvent("touch", "down", x = x, y = y)
        if (!sequence.sendPrepared(proposed) {
            // beforeInject has now checked the live target/window. The time
            // belongs to this actual DOWN, never the start of its AX admission.
            down = now()
            if (second && down - requireNotNull(firstUp) >= doubleTapTimeoutMs)
                reject("second_down", down, "DOUBLE_TAP_CADENCE_EXCEEDED")
            cadence(PressCadenceFact(if (second) "second_down" else "first_down", down, firstUp, doubleTapTimeoutMs))
            proposed.copy(down = down, time = down)
        }) return false
        val remainingHold = down + holdMs - now()
        if (remainingHold > 0) wait(remainingHold)
        val accepted = sequence.sendPrepared(proposed.copy(action = "up", down = down)) {
            val up = now()
            if (doubleTap && up - down >= tapLimitMs)
                reject(if (second) "second_up" else "first_up", up, "DOUBLE_TAP_CONTACT_TOO_LONG")
            if (!second) firstUp = up
            cadence(PressCadenceFact(if (second) "second_up" else "first_up", up, firstUp, doubleTapTimeoutMs))
            proposed.copy(action = "up", down = down, time = up)
        }
        return accepted
    }
    if (!contact(false)) return false
    if (!doubleTap) return true
    // SDK dispatch/drain has already spent part of the inter-tap interval.
    // Wait only its remainder; the second contact belongs to this admission.
    val remaining = requireNotNull(firstUp) + 100 - now()
    if (remaining > 0) wait(remaining)
    return contact(true)
}
