package dev.vilox.mobile

import org.junit.Assert.*
import org.junit.Test

class InputSequenceTest {
    @Test fun failedReadbackAfterAcknowledgedKeyIsTerminalFailure() {
        val sink = Sink(); val ledger = Ledger()
        assertTrue(InputSequence(sink, ledger).run { sequence ->
            sequence.send(NativeEvent("key", "down", code = 3)) &&
            sequence.send(NativeEvent("key", "up", code = 3)) &&
            sequence.verify { error("readback unavailable") }
        })
        assertEquals(listOf(false), ledger.outcomes)
        assertEquals(listOf("down", "up"), sink.events.map { it.action })
    }
    private class Ledger(val failAt: Int = -1): SequenceLedger {
        var calls = 0
        val outcomes = mutableListOf<Boolean>()
        override fun progress(events: Int, activeContact: Boolean) { if (calls++ == failAt) error("durable write failed") }
        override fun settled(success: Boolean, events: Int) { outcomes.add(success) }
    }
    private class Sink(val behavior: (NativeEvent) -> Boolean = { true }): InputSink {
        val events = mutableListOf<NativeEvent>()
        override fun inject(event: NativeEvent): Boolean { events.add(event); return behavior(event) }
    }
    @Test fun noInjectionAfterFailedProgressWrite() {
        val sink = Sink();val ledger = Ledger(0)
        assertFalse(InputSequence(sink,ledger).run { it.send(NativeEvent("touch","down")) })
        assertTrue(sink.events.isEmpty());assertTrue(ledger.outcomes.isEmpty())
    }
    @Test fun closesOriginalContactAfterAnUpFailureAndRecordsAnError() {
        val sink = Sink { it.action != "up" };val ledger = Ledger()
        assertTrue(InputSequence(sink,ledger).run { it.send(NativeEvent("touch","down")) && it.send(NativeEvent("touch","up")) })
        assertEquals(listOf("down","up","cancel"),sink.events.map{it.action})
        assertEquals(listOf(false),ledger.outcomes)
    }
    @Test fun closesContactsAfterPartialGestureButKeepsAnExceptionUnknown() {
        val sink = Sink { if(it.action=="move") error("native exception");true };val ledger=Ledger()
        assertFalse(InputSequence(sink,ledger).run { it.send(NativeEvent("touch","down")) && it.send(NativeEvent("touch","move")) })
        assertEquals(listOf("down","move","cancel"),sink.events.map{it.action});assertTrue(ledger.outcomes.isEmpty())
    }
    @Test fun failedContactClosureCannotProduceATerminalReceipt() {
        val sink=Sink { it.action=="down" };val ledger=Ledger()
        assertFalse(InputSequence(sink,ledger).run { it.send(NativeEvent("touch","down")) && it.send(NativeEvent("touch","up")) })
        assertTrue(ledger.outcomes.isEmpty())
    }
    @Test fun closesTheOwnedKeyAfterAKeyUpFailure() {
        var up = 0;val sink=Sink { if(it.kind=="key" && it.action=="up") ++up>1 else true };val ledger=Ledger()
        assertTrue(InputSequence(sink,ledger).run { it.send(NativeEvent("key","down",code=42)) && it.send(NativeEvent("key","up",code=42)) })
        assertEquals(listOf("down","up","up"),sink.events.map{it.action});assertEquals(listOf(false),ledger.outcomes)
    }
    @Test fun successfulSequenceFinishesOnlyAfterTheLastClosingEvent() {
        val sink=Sink();val ledger=Ledger()
        assertTrue(InputSequence(sink,ledger).run { it.send(NativeEvent("touch","down")) && it.send(NativeEvent("touch","up")) })
        assertEquals(listOf(true),ledger.outcomes);assertEquals(listOf("down","up"),sink.events.map{it.action})
    }
    @Test fun closingAKeyRetainsItsOriginalDeviceAndModifiers() {
        val original=NativeEvent("key","down",code=59,metaState=1,deviceId=7,source=257,down=123)
        val sink=Sink { it.action!="up" || it.metaState==1 && it.deviceId==7 && it.down==123L };val ledger=Ledger()
        assertTrue(InputSequence(sink,ledger).run { it.send(original);false })
        assertEquals(original.copy(action="up"),sink.events.last());assertEquals(listOf(false),ledger.outcomes)
    }
    @Test fun stopBeforeDispatchCannotEmitTheFirstEvent() {
        val sink = Sink()
        val ledger = object : SequenceLedger {
            override fun progress(events: Int, activeContact: Boolean) {}
            override fun settled(success: Boolean, events: Int) { assertFalse(success); assertEquals(0, events) }
            override fun dispatch(events: Int, activeContact: Boolean, action: () -> Boolean): Boolean {
                throw SequenceFenced()
            }
        }
        assertTrue(InputSequence(sink, ledger).run { it.send(NativeEvent("touch", "down")) })
        assertTrue(sink.events.isEmpty())
    }
    @Test fun stopAfterOwnedDownBlocksMovesButAllowsOnlyItsClosingCancel() {
        var fenced = false
        val sink = Sink { event -> if (event.action == "down") fenced = true; true }
        val ledger = object : SequenceLedger {
            override fun progress(events: Int, activeContact: Boolean) {}
            override fun settled(success: Boolean, events: Int) { assertFalse(success); assertEquals(2, events) }
            override fun dispatch(events: Int, activeContact: Boolean, action: () -> Boolean): Boolean {
                if (fenced) throw SequenceFenced()
                return action()
            }
        }
        assertTrue(InputSequence(sink, ledger).run {
            it.send(NativeEvent("touch", "down")) && it.send(NativeEvent("touch", "move"))
        })
        assertEquals(listOf("down", "cancel"), sink.events.map { it.action })
    }
    @Test fun stopAfterOwnedKeyDownClosesThatKeyWithoutDispatchingAnotherKey() {
        var fenced = false
        val sink = Sink { event -> if (event.action == "down") fenced = true; true }
        val ledger = object : SequenceLedger {
            override fun progress(events: Int, activeContact: Boolean) {}
            override fun settled(success: Boolean, events: Int) { assertFalse(success); assertEquals(2, events) }
            override fun dispatch(events: Int, activeContact: Boolean, action: () -> Boolean): Boolean {
                if (fenced) throw SequenceFenced()
                return action()
            }
        }
        assertTrue(InputSequence(sink, ledger).run {
            it.send(NativeEvent("key", "down", code = 42)) && it.send(NativeEvent("key", "down", code = 43))
        })
        assertEquals(listOf(42 to "down", 42 to "up"), sink.events.map { it.code to it.action })
    }
    @Test fun knownFenceStillCannotSettleIfOwnedContactClosureFails() {
        var fenced = false
        val sink = Sink { event -> if (event.action == "down") { fenced = true; true } else false }
        val ledger = object : SequenceLedger {
            override fun progress(events: Int, activeContact: Boolean) {}
            override fun settled(success: Boolean, events: Int) { fail("failed contact closure must remain unresolved") }
            override fun dispatch(events: Int, activeContact: Boolean, action: () -> Boolean): Boolean {
                if (fenced) throw SequenceFenced()
                return action()
            }
        }
        assertFalse(InputSequence(sink, ledger).run {
            it.send(NativeEvent("touch", "down")) && it.send(NativeEvent("touch", "move"))
        })
        assertEquals(listOf("down", "cancel"), sink.events.map { it.action })
    }
    @Test fun textActionCannotRunBeforeItsDurableDispatch() {
        var called = false
        val ledger = Ledger(0)
        assertFalse(InputSequence(Sink(), ledger).run { it.perform { called = true; true } })
        assertFalse(called)
        assertTrue(ledger.outcomes.isEmpty())
    }
    @Test fun thrownTextActionStaysUnknownWithoutRetry() {
        var calls = 0
        val ledger = Ledger()
        assertFalse(InputSequence(Sink(), ledger).run { it.perform { calls++; error("native text completion unavailable") } })
        assertEquals(1, calls)
        assertTrue(ledger.outcomes.isEmpty())
    }
    @Test fun nativeTextActionReturningFalseProducesTerminalError() {
        val ledger = Ledger()
        assertTrue(InputSequence(Sink(), ledger).run { it.perform { false } })
        assertEquals(listOf(false), ledger.outcomes)
    }
    @Test fun failedFocusReadAfterCompletedTapSettlesErrorWithoutDispatchingText() {
        val sink = Sink(); val ledger = Ledger()
        var textCalls = 0
        assertTrue(InputSequence(sink, ledger).run { sequence ->
            sequence.send(NativeEvent("touch", "down")) &&
                sequence.send(NativeEvent("touch", "up")) &&
                sequence.verify { error("focus unavailable") } &&
                sequence.perform { textCalls++; true }
        })
        assertEquals(0, textCalls)
        assertEquals(listOf("down", "up"), sink.events.map { it.action })
        assertEquals(listOf(false), ledger.outcomes)
    }
    @Test fun failedTextReadbackAfterCompletedMutationSettlesErrorWithoutReplay() {
        val sink = Sink(); val ledger = Ledger()
        var textCalls = 0
        assertTrue(InputSequence(sink, ledger).run { sequence ->
            sequence.send(NativeEvent("touch", "down")) &&
                sequence.send(NativeEvent("touch", "up")) &&
                sequence.verify { true } &&
                sequence.perform { textCalls++; true } &&
                sequence.verify { error("text readback unavailable") }
        })
        assertEquals(1, textCalls)
        assertEquals(listOf("down", "up"), sink.events.map { it.action })
        assertEquals(listOf(false), ledger.outcomes)
    }
    @Test fun thrownTextMutationAfterCompletedTapStillCannotProduceTerminalReceipt() {
        val sink = Sink(); val ledger = Ledger()
        var textCalls = 0
        var readbackCalls = 0
        assertFalse(InputSequence(sink, ledger).run { sequence ->
            sequence.send(NativeEvent("touch", "down")) &&
                sequence.send(NativeEvent("touch", "up")) &&
                sequence.verify { true } &&
                sequence.perform { textCalls++; error("native text completion unavailable") } &&
                sequence.verify { readbackCalls++; true }
        })
        assertEquals(1, textCalls)
        assertEquals(0, readbackCalls)
        assertEquals(listOf("down", "up"), sink.events.map { it.action })
        assertTrue(ledger.outcomes.isEmpty())
    }
    @Test fun cancelledPinchClosesBothOriginalPointers() {
        val points = listOf(TouchPoint(0, 10f, 20f), TouchPoint(1, 30f, 20f))
        val sink = Sink { event -> if (event.action == "move") error("native move completion unknown"); true }
        val ledger = Ledger()
        assertFalse(InputSequence(sink, ledger).run {
            it.send(NativeEvent("touch", "down", pointers = points.take(1))) &&
                it.send(NativeEvent("touch", "pointerDown", pointers = points, actionIndex = 1)) &&
                it.send(NativeEvent("touch", "move", pointers = points))
        })
        assertEquals("cancel", sink.events.last().action)
        assertEquals(points, sink.events.last().pointers)
        assertTrue(ledger.outcomes.isEmpty())
    }
    @Test fun fenceAfterSecondFingerLiftClosesOnlyRemainingOriginalPointer() {
        val points = listOf(TouchPoint(0, 10f, 20f), TouchPoint(1, 30f, 20f))
        var fenced = false
        val sink = Sink { event -> if (event.action == "pointerUp") fenced = true; true }
        val ledger = object : SequenceLedger {
            override fun progress(events: Int, activeContact: Boolean) {}
            override fun settled(success: Boolean, events: Int) { assertFalse(success) }
            override fun dispatch(events: Int, activeContact: Boolean, action: () -> Boolean): Boolean {
                if (fenced) throw SequenceFenced()
                return action()
            }
        }
        assertTrue(InputSequence(sink, ledger).run {
            it.send(NativeEvent("touch", "down", pointers = points.take(1))) &&
                it.send(NativeEvent("touch", "pointerDown", pointers = points, actionIndex = 1)) &&
                it.send(NativeEvent("touch", "pointerUp", pointers = points, actionIndex = 1)) &&
                it.send(NativeEvent("touch", "up", pointers = points.take(1)))
        })
        assertEquals("cancel", sink.events.last().action)
        assertEquals(points.take(1), sink.events.last().pointers)
    }
}
