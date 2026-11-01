package dev.vilox.mobile

import org.junit.Assert.*
import org.junit.Test

class PointerPressTest {
    @Test fun doubleTapHasFourOrderedEventsInOneOwnedSequence() {
        var clock = 1L
        val events = mutableListOf<NativeEvent>()
        val sequence = InputSequence(object : InputSink {
            override fun inject(event: NativeEvent): Boolean { events.add(event); return true }
        }) {}
        val result = sequence.run {
            pointerPress(it, 20f, 40f, true, 0, { clock }) { clock += it }
        }
        assertEquals("completed", result.status)
        assertEquals(listOf("down", "up", "down", "up"), events.map { it.action })
        assertEquals(listOf(1L, 1L, 101L, 101L), events.map { it.down })
        assertTrue(events.all { it.x == 20f && it.y == 40f })
    }

    @Test fun stopDuringHoldCancelsTheContactAndNeverStartsAnother() {
        val events = mutableListOf<NativeEvent>()
        val sequence = InputSequence(object : InputSink {
            override fun inject(event: NativeEvent): Boolean { events.add(event); return true }
        }) {}
        val result = sequence.run {
            pointerPress(it, 20f, 40f, false, 1500, { 1L }) { throw ExecutionSession.Stopped() }
        }
        assertEquals("failed", result.status)
        assertTrue(result.partial)
        assertEquals(listOf("down", "cancel"), events.map { it.action })
    }

    @Test fun holdDurationIsPreservedAndFailedFirstContactIsNotRetried() {
        var clock = 1L
        val events = mutableListOf<NativeEvent>()
        val sequence = InputSequence(object : InputSink {
            override fun inject(event: NativeEvent): Boolean { events.add(event); return true }
        }) {}
        val result = sequence.run {
            pointerPress(it, 1f, 2f, false, 4200, { clock }) { clock += it }
        }
        assertEquals("completed", result.status)
        assertEquals(4201L, clock)
        assertEquals(listOf("down", "up"), events.map { it.action })
        val failed = mutableListOf<String>()
        val rejected = InputSequence(object : InputSink {
            override fun inject(event: NativeEvent): Boolean { failed.add(event.action); return event.action == "cancel" }
        }) {}.run { pointerPress(it, 1f, 2f, true, 0, { clock }) { error("no second contact") } }
        assertEquals("failed", rejected.status)
        assertEquals(listOf("down", "cancel"), failed)
    }
}
