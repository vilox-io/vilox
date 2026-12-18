package dev.vilox.mobile

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class InputSequenceTest {
    private class FakeSink(private val onInject: (NativeEvent) -> Boolean) : InputSink {
        val events = mutableListOf<NativeEvent>()

        override fun inject(event: NativeEvent): Boolean {
            events.add(event)
            return onInject(event)
        }
    }

    @Test
    fun throwingFirstTouchDownIsUnknownAndRunsCleanup() {
        val sink = FakeSink { event ->
            if (event.kind == "touch" && event.action == "down") throw IllegalStateException("down failed")
            true
        }

        val completion = InputSequence(sink, {}).run { sequence ->
            sequence.send(NativeEvent("touch", "down", x = 12f, y = 34f))
        }

        assertEquals("interrupted", completion.status)
        assertEquals("unknown", completion.effect)
        assertEquals("SDK_COMPLETION_UNAVAILABLE", completion.code)
        assertTrue(completion.partial)
        val diagnostics = requireNotNull(completion.diagnostics)
        assertEquals(1L, diagnostics.mutationsStarted)
        assertEquals("unknown", diagnostics.effect)
        assertEquals("interrupted", diagnostics.status)
        assertTrue(diagnostics.cleanupConfirmed)
        assertFalse(diagnostics.contactOpen)
        assertEquals(listOf("down", "cancel"), sink.events.map { it.action })
    }

    @Test
    fun throwingFirstKeyDownIsUnknownAndReleasesKey() {
        val sink = FakeSink { event ->
            if (event.kind == "key" && event.action == "down") throw IllegalStateException("key failed")
            true
        }

        val completion = InputSequence(sink, {}).run { sequence ->
            sequence.send(NativeEvent("key", "down", code = 66))
        }

        assertEquals("interrupted", completion.status)
        assertEquals("unknown", completion.effect)
        assertEquals("SDK_COMPLETION_UNAVAILABLE", completion.code)
        assertTrue(completion.partial)
        val diagnostics = requireNotNull(completion.diagnostics)
        assertEquals(1L, diagnostics.mutationsStarted)
        assertEquals("unknown", diagnostics.effect)
        assertTrue(diagnostics.cleanupConfirmed)
        assertFalse(diagnostics.keysOpen)
        assertEquals(listOf("down", "up"), sink.events.map { it.action })
    }

    @Test
    fun throwingFirstPerformIsUnknown() {
        val completion = InputSequence(FakeSink { true }, {}).run { sequence ->
            sequence.perform { throw IllegalStateException("focus failed") }
        }

        assertEquals("interrupted", completion.status)
        assertEquals("unknown", completion.effect)
        assertEquals("SDK_COMPLETION_UNAVAILABLE", completion.code)
        assertTrue(completion.partial)
        assertEquals(1L, completion.diagnostics?.mutationsStarted)
    }

    @Test
    fun throwingPerformAfterAcceptedEffectRemainsApplied() {
        val completion = InputSequence(FakeSink { true }, {}).run { sequence ->
            sequence.verify { true } &&
                sequence.perform { true } &&
                sequence.verify { true } &&
                sequence.perform { throw IllegalStateException("paste failed") }
        }

        assertEquals("interrupted", completion.status)
        assertEquals("applied", completion.effect)
        assertTrue(completion.partial)
        assertEquals(2L, completion.diagnostics?.mutationsStarted)
    }

    @Test
    fun refusedInjectionWithFailedCleanupIsUnknown() {
        val sink = FakeSink { event ->
            if (event.action == "down") false else throw IllegalStateException("cleanup failed")
        }

        val completion = InputSequence(sink, {}).run { sequence ->
            sequence.send(NativeEvent("touch", "down"))
        }

        assertEquals("interrupted", completion.status)
        assertEquals("unknown", completion.effect)
        assertTrue(completion.partial)
        assertFalse(completion.diagnostics?.cleanupConfirmed == true)
        assertTrue(completion.diagnostics?.contactOpen == true)
    }

    @Test
    fun refusedInjectionWithConfirmedCleanupStaysNotApplied() {
        val sink = FakeSink { event -> event.action != "down" }

        val completion = InputSequence(sink, {}).run { sequence ->
            sequence.send(NativeEvent("touch", "down"))
        }

        assertEquals("failed", completion.status)
        assertEquals("not_applied", completion.effect)
        assertEquals(1L, completion.diagnostics?.mutationsStarted)
        assertTrue(completion.diagnostics?.cleanupConfirmed == true)
        assertFalse(completion.diagnostics?.contactOpen == true)
        assertEquals(listOf("down", "cancel"), sink.events.map { it.action })
    }

    @Test
    fun preflightExceptionBeforeMutationStaysNotApplied() {
        val sink = object : InputSink {
            override fun beforeInject(event: NativeEvent) { throw IllegalStateException("preflight failed") }
            override fun inject(event: NativeEvent): Boolean = error("inject must not run")
        }

        val completion = InputSequence(sink, {}).run { sequence ->
            sequence.send(NativeEvent("touch", "down"))
        }

        assertEquals("failed", completion.status)
        assertEquals("not_applied", completion.effect)
        assertEquals("SDK_OR_READBACK_FAILED", completion.code)
        assertFalse(completion.partial)
        assertEquals(0L, completion.diagnostics?.mutationsStarted)
    }

    @Test
    fun stopBeforeMutationIsRejectedWithoutEffect() {
        val sink = FakeSink { true }

        val completion = InputSequence(sink, { throw ExecutionSession.Stopped() }).run { sequence ->
            sequence.send(NativeEvent("touch", "down"))
        }

        assertEquals("rejected", completion.status)
        assertEquals("not_applied", completion.effect)
        assertEquals("EXECUTION_SESSION_STOPPING", completion.code)
        assertFalse(completion.partial)
        assertEquals(0L, completion.diagnostics?.mutationsStarted)
        assertTrue(sink.events.isEmpty())
    }
}
