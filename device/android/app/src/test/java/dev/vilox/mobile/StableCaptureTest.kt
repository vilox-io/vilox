package dev.vilox.mobile

import org.junit.Assert.*
import org.junit.Test

class StableCaptureTest {
    private data class State(val handle: Int, val fingerprint: CaptureFingerprint)
    private val root = Any()
    private val window = CaptureWindow(7, 1, 0, null, emptyList(), listOf(0, 0, 320, 640), true, true, false, "Demo",
        0, listOf(TouchRect(0, 0, 320, 640)), true)
    private fun fingerprint() = CaptureFingerprint("11", "dev.vilox.demo", 7, 42, listOf(window),
        "text=Vilox;bounds=20,382,300,430;visible=true;focused=false;checked=false", mapOf("0" to root))

    private fun rejectThenAccept(changed: CaptureFingerprint) {
        var time = 0L
        var nextImage = 0
        val initial = fingerprint()
        val samples = ArrayDeque(listOf(State(1, initial), State(2, changed), State(3, changed), State(4, changed)))
        val releasedStates = mutableListOf<Int>()
        val releasedImages = mutableListOf<Int>()
        val projected = mutableListOf<Int>()
        val order = mutableListOf<String>()
        val result = StableCapture({ time }, { remaining ->
            assertTrue(remaining in 1..1000)
            order.add("idle"); time += 100
        }, { order.add("sample"); samples.removeFirst() }, { order.add("image"); ++nextImage },
            { a, b -> a.fingerprint == b.fingerprint }, { releasedStates.add(it.handle) }, { releasedImages.add(it) }).read(1000) {
            projected.add(it.handle)
            it.fingerprint.nodeValues
        }
        assertEquals(4, result.state.handle)
        assertEquals(2, result.image)
        assertEquals(listOf(3), projected)
        assertSame(changed.nodeValues, result.peer)
        assertEquals(listOf(1, 2, 3), releasedStates)
        assertEquals(listOf(1), releasedImages)
        assertEquals(listOf("idle", "sample", "image", "sample", "idle", "sample", "image", "sample"), order)
    }

    @Test fun screenshotIsDiscardedAcrossWindowDismissalAndNativeNodeReplacement() {
        rejectThenAccept(fingerprint().copy(activeWindowId = 9, windows = listOf(window.copy(id = 9))))
        // Equal visible values do not make two different native nodes identical.
        rejectThenAccept(fingerprint().copy(nodeIdentities = mapOf("0" to Any())))
        rejectThenAccept(fingerprint().copy(windows = listOf(window.copy(childIds = listOf(8)))))
        rejectThenAccept(fingerprint().copy(windows = listOf(window.copy(bounds = listOf(25, 0, 320, 640)))))
        rejectThenAccept(fingerprint().copy(windows = listOf(window.copy(layer = 3))))
        rejectThenAccept(fingerprint().copy(windows = listOf(window.copy(touchRegion = listOf(TouchRect(0, 0, 320, 394))))))
        rejectThenAccept(fingerprint().copy(windows = listOf(window.copy(displayId = 2))))
    }

    @Test fun valueGeometryVisibilityAndInputStateChangesCannotShareAnAcceptedImage() {
        for (values in listOf("text=Vilox second", "bounds=45,382,320,430", "visible=false", "focused=true", "checked=true"))
            rejectThenAccept(fingerprint().copy(nodeValues = values))
        rejectThenAccept(fingerprint().copy(epoch = "12"))
        rejectThenAccept(fingerprint().copy(app = "other.app"))
        rejectThenAccept(fingerprint().copy(eventGeneration = 43))
    }

    @Test fun unchangedFreshSamplesRetainOnlyTheReturnedNativeHandlesAndImage() {
        var next = 0
        val released = mutableListOf<Int>()
        val images = mutableListOf<Int>()
        val result = StableCapture({ 0L }, {}, { State(++next, fingerprint()) }, { 5 },
            { a, b -> a.fingerprint == b.fingerprint }, { released.add(it.handle) }, { images.add(it) }).read(1000) { it.fingerprint.nodeValues }
        assertEquals(2, result.state.handle)
        assertEquals(5, result.image)
        assertEquals(listOf(1), released)
        assertTrue(images.isEmpty())
    }

    @Test fun lateStableReadStillExpiresAndReleasesBothSamplesAndTheImage() {
        var time = 0L
        var next = 0
        val released = mutableListOf<Int>()
        val images = mutableListOf<Int>()
        assertThrows(StableCapture.Unavailable::class.java) {
            StableCapture({ time }, { time += 1 }, { time += 5; State(++next, fingerprint()) }, { 5 },
                { a, b -> a.fingerprint == b.fingerprint }, { released.add(it.handle) }, { images.add(it) }).read(10) { it.fingerprint.nodeValues }
        }
        assertEquals(2, next)
        assertEquals(listOf(1, 2), released)
        assertEquals(listOf(5), images)
    }

    @Test fun repeatedWindowChangesEndAtTheReadBudgetWithoutReturningAMixedFrame() {
        var time = 0L
        var next = 0
        val released = mutableListOf<Int>()
        val images = mutableListOf<Int>()
        assertThrows(StableCapture.Unavailable::class.java) {
            StableCapture({ time }, { time += 100 }, { State(++next, fingerprint().copy(eventGeneration = next.toLong())) },
                { next }, { a, b -> a.fingerprint == b.fingerprint }, { released.add(it.handle) }, { images.add(it) }).read(250) { it.fingerprint.nodeValues }
        }
        assertEquals(4, next)
        assertEquals(listOf(1, 2, 3, 4), released)
        assertEquals(listOf(1, 3), images)
    }

    @Test fun disappearedNodeAfterScreenshotIsRetriedAsAReadAndItsImageIsReleased() {
        var time = 0L
        var next = 0
        val released = mutableListOf<Int>()
        val images = mutableListOf<Int>()
        val result = StableCapture({ time }, { time += 100 }, {
            if (++next == 2) throw StableCapture.Changed()
            State(next, fingerprint())
        }, { next }, { a, b -> a.fingerprint == b.fingerprint }, { released.add(it.handle) }, { images.add(it) }).read(1000) { it.fingerprint.nodeValues }
        assertEquals(4, result.state.handle)
        assertEquals(listOf(1, 3), released)
        assertEquals(listOf(1), images)
    }

    @Test fun unexpectedCaptureFailurePropagatesInsteadOfBecomingAStableRead() {
        val failure = IllegalStateException("screenshot unavailable")
        val released = mutableListOf<Int>()
        val screenshot: () -> Int = { throw failure }
        val caught = assertThrows(IllegalStateException::class.java) {
            StableCapture({ 0L }, {}, { State(1, fingerprint()) }, screenshot,
                { a, b -> a.fingerprint == b.fingerprint }, { released.add(it.handle) }, {}).read(1000) { it.fingerprint.nodeValues }
        }
        assertSame(failure, caught)
        assertEquals(listOf(1), released)
    }

    @Test fun acceptedPeerIsTheIndependentBeforeValueAndAfterHandlesRemainRetained() {
        val beforeValues = String("[{\"nodeId\":\"capture:0\",\"text\":\"before-frozen\"}]".toCharArray())
        val afterValues = String(beforeValues.toCharArray())
        assertNotSame(beforeValues, afterValues)
        val before = State(1, fingerprint().copy(nodeValues = beforeValues))
        val after = State(2, fingerprint().copy(nodeValues = afterValues))
        val samples = ArrayDeque(listOf(before, after))
        val released = mutableListOf<Int>()
        val images = mutableListOf<Int>()
        val result = StableCapture({ 0L }, {}, { samples.removeFirst() }, { 7 },
            { a, b -> a.fingerprint == b.fingerprint }, { released.add(it.handle) }, { images.add(it) }).read(1000) {
            assertSame(before, it)
            assertTrue(released.isEmpty())
            it.fingerprint.nodeValues
        }
        assertSame(beforeValues, result.peer)
        assertNotSame(afterValues, result.peer)
        assertSame(after, result.state)
        assertEquals(7, result.image)
        assertEquals(listOf(1), released)
        assertTrue(images.isEmpty())
    }

    @Test fun failedOrCancelledBeforeProjectionReleasesBothSamplesAndTheScreenshot() {
        for (failure in listOf(IllegalArgumentException("projection failed"),
                java.util.concurrent.CancellationException("read cancelled"), InterruptedException("read interrupted"))) {
            var next = 0
            val released = mutableListOf<Int>()
            val images = mutableListOf<Int>()
            val caught = assertThrows(failure.javaClass) {
                StableCapture({ 0L }, {}, { State(++next, fingerprint()) }, { 9 },
                    { a, b -> a.fingerprint == b.fingerprint }, { released.add(it.handle) }, { images.add(it) }).read<String>(1000) {
                    assertEquals(1, it.handle)
                    assertTrue(released.isEmpty())
                    throw failure
                }
            }
            assertSame(failure, caught)
            assertEquals(2, next)
            assertEquals(listOf(1, 2), released)
            assertEquals(listOf(9), images)
        }
    }

    @Test fun cancellationDuringTheAfterSampleNeverProjectsOrRetainsTheScreenshot() {
        var next = 0
        var projected = false
        val released = mutableListOf<Int>()
        val images = mutableListOf<Int>()
        val failure = java.util.concurrent.CancellationException("sample cancelled")
        val caught = assertThrows(java.util.concurrent.CancellationException::class.java) {
            StableCapture({ 0L }, {}, {
                if (++next == 2) throw failure
                State(next, fingerprint())
            }, { 9 }, { a, b -> a.fingerprint == b.fingerprint }, { released.add(it.handle) }, { images.add(it) }).read(1000) {
                projected = true
                it.fingerprint.nodeValues
            }
        }
        assertSame(failure, caught)
        assertFalse(projected)
        assertEquals(listOf(1), released)
        assertEquals(listOf(9), images)
    }
}
