package dev.vilox.mobile

import org.junit.Assert.*
import org.junit.Test

/** Event ownership and SDK completion, independent of a UI test's business verdict. */
class InputSequenceTest {
    private class Sink(val behavior: (NativeEvent) -> Boolean = { true }) : InputSink {
        val events = mutableListOf<NativeEvent>()
        override fun inject(event: NativeEvent): Boolean { events.add(event); return behavior(event) }
    }
    private fun run(sink: Sink, check: () -> Unit = {}, body: (InputSequence) -> Boolean) = InputSequence(sink, check).run(body)

    @Test fun successfulSequenceCompletesAfterItsClosingEvent() {
        val sink = Sink()
        val result = run(sink) { it.send(NativeEvent("touch", "down")) && it.send(NativeEvent("touch", "up")) }
        assertEquals("completed", result.status); assertFalse(result.partial)
        assertEquals(listOf("down", "up"), sink.events.map { it.action })
    }
    @Test fun failedReadbackAfterCompletedMutationIsFailureWithoutReplaying() {
        val sink = Sink(); var actions = 0
        val result = run(sink) { it.perform { actions++; true } && it.verify { error("readback unavailable") } }
        assertEquals("failed", result.status); assertTrue(result.partial); assertEquals(1, actions)
    }
    @Test fun aFalseSdkResultIsKnownFailure() {
        assertEquals("failed", run(Sink()) { it.perform { false } }.status)
    }
    @Test fun aThrownSdkMutationRequiresRestartEvenWhenContactsCanBeClosed() {
        val sink = Sink { if (it.action == "move") error("native call did not return a result"); true }
        val result = run(sink) { it.send(NativeEvent("touch", "down")) && it.send(NativeEvent("touch", "move")) }
        assertEquals("interrupted", result.status); assertTrue(result.partial)
        assertEquals(listOf("down", "move", "cancel"), sink.events.map { it.action })
    }
    @Test fun closesOriginalContactAfterRejectedUp() {
        val sink = Sink { it.action != "up" }
        val result = run(sink) { it.send(NativeEvent("touch", "down")) && it.send(NativeEvent("touch", "up")) }
        assertEquals("failed", result.status)
        assertEquals(listOf("down", "up", "cancel"), sink.events.map { it.action })
    }
    @Test fun failedContactClosureCannotClaimStoppedSdk() {
        val result = run(Sink { it.action == "down" }) { it.send(NativeEvent("touch", "down")) && it.send(NativeEvent("touch", "up")) }
        assertEquals("interrupted", result.status)
    }
    @Test fun closesOnlyTheOwnedKeyWithItsOriginalMetadata() {
        val original = NativeEvent("key", "down", code = 59, metaState = 1, deviceId = 7, down = 123)
        val sink = Sink()
        assertEquals("failed", run(sink) { it.send(original); false }.status)
        assertEquals(original.copy(action = "up"), sink.events.last())
    }
    @Test fun rejectedKeyUpIsClosedAgainWithoutPressingAnotherKey() {
        var ups = 0
        val sink = Sink { it.action != "up" || ++ups > 1 }
        val result = run(sink) { it.send(NativeEvent("key", "down", code = 42)) && it.send(NativeEvent("key", "up", code = 42)) }
        assertEquals("failed", result.status)
        assertEquals(listOf("down", "up", "up"), sink.events.map { it.action })
    }
    @Test fun stopBeforeDispatchDoesNotEmitAnEvent() {
        val sink = Sink()
        val result = run(sink, { throw ExecutionSession.Stopped() }) { it.send(NativeEvent("touch", "down")) }
        assertEquals("rejected", result.status); assertFalse(result.partial); assertTrue(sink.events.isEmpty())
    }
    @Test fun stopAfterDownBlocksMovesButClosesItsContact() {
        var stopped = false
        val sink = Sink { if (it.action == "down") stopped = true; true }
        val result = run(sink, { if (stopped) throw ExecutionSession.Stopped() }) {
            it.send(NativeEvent("touch", "down")) && it.send(NativeEvent("touch", "move"))
        }
        assertEquals("failed", result.status); assertTrue(result.partial)
        assertEquals(listOf("down", "cancel"), sink.events.map { it.action })
    }
    @Test fun stopAfterKeyDownClosesOnlyThatKey() {
        var stopped = false
        val sink = Sink { if (it.action == "down") stopped = true; true }
        val result = run(sink, { if (stopped) throw ExecutionSession.Stopped() }) {
            it.send(NativeEvent("key", "down", code = 42)) && it.send(NativeEvent("key", "down", code = 43))
        }
        assertEquals("failed", result.status)
        assertEquals(listOf(42 to "down", 42 to "up"), sink.events.map { it.code to it.action })
    }
    @Test fun stopCannotHideFailedContactCleanup() {
        var stopped = false
        val sink = Sink { if (it.action == "down") { stopped = true; true } else false }
        val result = run(sink, { if (stopped) throw ExecutionSession.Stopped() }) {
            it.send(NativeEvent("touch", "down")) && it.send(NativeEvent("touch", "move"))
        }
        assertEquals("interrupted", result.status)
    }
    @Test fun aStoppedTextOperationDoesNotCallTheSdk() {
        var calls = 0
        val result = run(Sink(), { throw ExecutionSession.Stopped() }) { it.perform { calls++; true } }
        assertEquals("rejected", result.status); assertEquals(0, calls)
    }
    @Test fun aThrownTextMutationIsNotRepeatedOrReadBack() {
        var calls = 0; var reads = 0
        val result = run(Sink()) { it.perform { calls++; error("native completion unavailable") } && it.verify { reads++; true } }
        assertEquals("interrupted", result.status); assertEquals(1, calls); assertEquals(0, reads)
    }
    @Test fun cancelledPinchClosesBothOriginalPointers() {
        val points = listOf(TouchPoint(0, 10f, 20f), TouchPoint(1, 30f, 20f))
        var stopped = false
        val sink = Sink { if (it.action == "pointerDown") stopped = true; true }
        val result = run(sink, { if (stopped) throw ExecutionSession.Stopped() }) {
            it.send(NativeEvent("touch", "down", pointers = points.take(1))) &&
                it.send(NativeEvent("touch", "pointerDown", pointers = points, actionIndex = 1)) &&
                it.send(NativeEvent("touch", "move", pointers = points))
        }
        assertEquals("failed", result.status)
        assertEquals("cancel", sink.events.last().action); assertEquals(points, sink.events.last().pointers)
    }
    @Test fun stopAfterSecondFingerLiftClosesOnlyRemainingPointer() {
        val points = listOf(TouchPoint(0, 10f, 20f), TouchPoint(1, 30f, 20f))
        var stopped = false
        val sink = Sink { if (it.action == "pointerUp") stopped = true; true }
        run(sink, { if (stopped) throw ExecutionSession.Stopped() }) {
            it.send(NativeEvent("touch", "down", pointers = points.take(1))) &&
                it.send(NativeEvent("touch", "pointerDown", pointers = points, actionIndex = 1)) &&
                it.send(NativeEvent("touch", "pointerUp", pointers = points, actionIndex = 1)) &&
                it.send(NativeEvent("touch", "up", pointers = points.take(1)))
        }
        assertEquals(points.take(1), sink.events.last().pointers)
        assertEquals("cancel", sink.events.last().action)
    }
}
