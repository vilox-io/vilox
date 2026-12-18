package dev.vilox.mobile

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class NativeExecutorTest {
    private fun completion(
        status: String = "completed",
        code: String = "SDK_COMPLETED",
        effect: String = if (status == "completed") "applied" else "not_applied",
        partial: Boolean = status != "completed",
    ) = InputCompletion(status, code, partial, effect)

    @Test
    fun appendWithUnchangedReadbackIsFailedPartial() {
        val outcome = executeCompletionOutcome(completion(), append = true,
            appendAfter = "before", appendBaseline = "before")

        assertEquals("failed", outcome.status)
        assertEquals("TEXT_MUTATION_UNCONFIRMED", outcome.code)
        assertTrue(outcome.partial)
    }

    @Test
    fun appendWithFailedRefreshIsFailedPartial() {
        val outcome = executeCompletionOutcome(completion(), append = true,
            appendAfter = null, appendBaseline = "before")

        assertEquals("failed", outcome.status)
        assertEquals("TEXT_MUTATION_UNCONFIRMED", outcome.code)
        assertTrue(outcome.partial)
    }

    @Test
    fun appendWithConfirmedReadbackCompletes() {
        val outcome = executeCompletionOutcome(completion(), append = true,
            appendAfter = "before-after", appendBaseline = "before")

        assertEquals("completed", outcome.status)
        assertEquals("SDK_COMPLETED", outcome.code)
        assertFalse(outcome.partial)
    }

    @Test
    fun interruptedCompletionMapsToFailedPartial() {
        val outcome = executeCompletionOutcome(
            completion(status = "interrupted", code = "SDK_COMPLETION_UNAVAILABLE", effect = "unknown", partial = true),
            append = false, appendAfter = null, appendBaseline = null)

        assertEquals("failed", outcome.status)
        assertEquals("SDK_COMPLETION_UNAVAILABLE", outcome.code)
        assertTrue(outcome.partial)
    }

    @Test
    fun rejectedPreflightStaysRejectedNotPartial() {
        val outcome = executeCompletionOutcome(
            completion(status = "rejected", code = "EXECUTION_SESSION_STOPPING", effect = "not_applied", partial = false),
            append = false, appendAfter = null, appendBaseline = null)

        assertEquals("rejected", outcome.status)
        assertEquals("EXECUTION_SESSION_STOPPING", outcome.code)
        assertFalse(outcome.partial)
    }
}
