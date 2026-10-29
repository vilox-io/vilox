package dev.vilox.mobile

import android.view.accessibility.AccessibilityEvent
import org.junit.Assert.*
import org.junit.Test

class StableCaptureTest {
    @Test fun stateOnlyReadsAcceptTheFirstValidSampleWithoutTakingPixelsOrWaiting() {
        val reader = Reader()
        val accepted = CaptureRead({ reader.time }, { reader.waits.add(it) }).read(80) { remaining ->
            reader.stateAt(++reader.states).also { remaining() }
        }
        assertEquals(1, accepted.handle)
        assertEquals(10L, reader.time)
        assertEquals(0, reader.images)
        assertTrue(reader.waits.isEmpty())
    }

    @Test fun stateOnlyReadsCanOutlastSeveralKeyboardTransitionSamplesWithinTheOriginalDeadline() {
        val reader = Reader()
        val accepted = CaptureRead({ reader.time }, { reader.time += it }).read(200) { remaining ->
            val attempt = ++reader.states
            reader.time += 10
            remaining()
            if (attempt < 5) throw StableCapture.Changed()
            attempt
        }
        assertEquals(5, accepted)
        assertEquals(150L, reader.time)
        assertEquals(0, reader.images)
    }

    private val root = Any()
    private val window = CaptureWindow(7, 1, 0, null, emptyList(), listOf(0, 0, 320, 640), true, true, false, "Demo",
        0, listOf(TouchRect(0, 0, 320, 640)), true)
    private fun fingerprint() = CaptureFingerprint("11", "dev.vilox.demo", 7, 42, listOf(window),
        "text=Vilox;bounds=20,382,300,430;visible=true;focused=false;checked=false", mapOf("0" to root))
    private data class State(val handle: Int, val fingerprint: CaptureFingerprint)

    private inner class Reader {
        var time = 0L
        var states = 0
        var images = 0
        var stateAt: (Int) -> State = { time += 10; State(it, fingerprint()) }
        var imageAt: (Int) -> Int = { time += 10; it }
        var await: (Long) -> Unit = { time += it }
        val waits = mutableListOf<Long>()
        val releasedStates = mutableListOf<Int>()
        val releasedImages = mutableListOf<Int>()
        fun capture() = StableCapture(
            now = { time },
            wait = { duration -> assertTrue(duration in 1..25); waits.add(duration); await(duration) },
            sample = { remaining -> assertTrue(remaining > 0); stateAt(++states) },
            screenshot = { imageAt(++images) },
            same = { before, after -> before.fingerprint == after.fingerprint },
            releaseState = { releasedStates.add(it.handle) },
            releaseImage = { releasedImages.add(it) },
        )
        fun read(timeout: Long = 1000) = capture().read(timeout) { it.fingerprint.nodeValues }
    }

    @Test fun successfulCaptureUsesOnlyItsTwoBookendsWithoutAnExtraQuietInterval() {
        val reader = Reader()
        val result = reader.read(80)
        assertEquals(30L, reader.time)
        assertEquals(2, reader.states)
        assertEquals(1, reader.images)
        assertTrue(reader.waits.isEmpty())
        assertEquals(2, result.state.handle)
        assertEquals(listOf(1), reader.releasedStates)
        assertTrue(reader.releasedImages.isEmpty())
    }

    @Test fun caretSelectionDoesNotDiscardAnOtherwiseIdenticalCapture() {
        val generation = CaptureGeneration()
        val reader = Reader()
        reader.stateAt = { reader.time += 10; State(it, fingerprint().copy(eventGeneration = generation.get())) }
        reader.imageAt = {
            reader.time += 10
            generation.record(AccessibilityEvent.TYPE_VIEW_TEXT_SELECTION_CHANGED)
            it
        }
        val result = reader.read(80)
        assertEquals(2, result.state.handle)
        assertEquals(1, result.image)
        assertEquals(fingerprint().nodeValues, result.peer)
        assertTrue(reader.waits.isEmpty())
    }

    @Test fun actualContentFocusAndWindowEventsStillDiscardTheEarlierCapture() {
        for (event in listOf(AccessibilityEvent.TYPE_VIEW_TEXT_CHANGED,
                AccessibilityEvent.TYPE_WINDOW_CONTENT_CHANGED, AccessibilityEvent.TYPE_WINDOWS_CHANGED,
                AccessibilityEvent.TYPE_WINDOW_STATE_CHANGED, AccessibilityEvent.TYPE_VIEW_FOCUSED)) {
            val generation = CaptureGeneration()
            val reader = Reader()
            reader.stateAt = { reader.time += 10; State(it, fingerprint().copy(eventGeneration = generation.get())) }
            reader.imageAt = {
                reader.time += 10
                if (it == 1) generation.record(event)
                it
            }
            val result = reader.read()
            assertEquals(4, result.state.handle)
            assertEquals(2, result.image)
            assertEquals(listOf(1), reader.releasedImages)
        }
    }

    private fun rejectThenAccept(changed: CaptureFingerprint) {
        val reader = Reader()
        reader.stateAt = { reader.time += 10; State(it, if (it == 1) fingerprint() else changed) }
        val projected = mutableListOf<Int>()
        val result = reader.capture().read(1000) { projected.add(it.handle); it.fingerprint.nodeValues }
        assertEquals(4, result.state.handle)
        assertEquals(2, result.image)
        assertEquals(listOf(3), projected)
        assertEquals(changed.nodeValues, result.peer)
        assertEquals(listOf(1, 2, 3), reader.releasedStates)
        assertEquals(listOf(1), reader.releasedImages)
        assertEquals(listOf(25L), reader.waits)
    }

    @Test fun screenshotRequiresCompleteWindowAndNativeIdentityBookends() {
        rejectThenAccept(fingerprint().copy(activeWindowId = 9))
        rejectThenAccept(fingerprint().copy(nodeIdentities = mapOf("0" to Any())))
        for (changed in listOf(window.copy(id = 9), window.copy(childIds = listOf(8)),
                window.copy(bounds = listOf(25, 0, 320, 640)), window.copy(layer = 3),
                window.copy(touchRegion = listOf(TouchRect(0, 0, 320, 394))),
                window.copy(displayId = 2), window.copy(focused = false))) {
            rejectThenAccept(fingerprint().copy(windows = listOf(changed)))
        }
    }

    @Test fun fullValueGeometryVisibilityAndInputStateBookendsRemainRequired() {
        for (values in listOf("text=Vilox second", "bounds=45,382,320,430", "visible=false", "focused=true", "checked=true"))
            rejectThenAccept(fingerprint().copy(nodeValues = values))
        rejectThenAccept(fingerprint().copy(sessionId = "12"))
        rejectThenAccept(fingerprint().copy(app = "other.app"))
        rejectThenAccept(fingerprint().copy(eventGeneration = 43))
    }

    @Test fun continuouslyChangingReadsYieldWithinTheirOriginalBudget() {
        val reader = Reader()
        reader.stateAt = { reader.time += 1; State(it, fingerprint().copy(eventGeneration = it.toLong())) }
        assertThrows(StableCapture.Unavailable::class.java) { reader.read(250) }
        assertEquals(250L, reader.time)
        assertTrue(reader.states < 30)
        assertTrue(reader.waits.isNotEmpty())
        assertEquals(reader.states, reader.releasedStates.size)
        assertEquals(reader.images, reader.releasedImages.size)
    }

    @Test fun exhaustedReadsKeepTheLastInvalidationCause() {
        var time = 0L
        val change = StableCapture.Changed("window generation changed")
        val failure = assertThrows(StableCapture.Unavailable::class.java) {
            CaptureRead({ time }, { time += it }).read<Int>(12) { throw change }
        }
        assertSame(change, failure.cause)
        assertEquals(12L, time)
    }

    @Test fun missingNodeUsesOnlyTheRemainingBudget() {
        val reader = Reader()
        reader.stateAt = { throw StableCapture.Changed() }
        assertThrows(StableCapture.Unavailable::class.java) { reader.read(12) }
        assertEquals(12L, reader.time)
        assertEquals(listOf(12L), reader.waits)
        assertEquals(0, reader.images)
    }

    @Test fun changedAfterSampleReleasesImageBeforeRetryingReads() {
        val reader = Reader()
        reader.stateAt = { if (it == 2) throw StableCapture.Changed() else State(it, fingerprint()) }
        val result = reader.read()
        assertEquals(4, result.state.handle)
        assertEquals(listOf(1, 3), reader.releasedStates)
        assertEquals(listOf(1), reader.releasedImages)
    }

    @Test fun expiredScreenshotCannotStartAnotherSnapshot() {
        val reader = Reader()
        reader.imageAt = { reader.time += 100; it }
        assertThrows(StableCapture.Unavailable::class.java) { reader.read(80) }
        assertEquals(1, reader.states)
        assertEquals(listOf(1), reader.releasedStates)
        assertEquals(listOf(1), reader.releasedImages)
    }

    @Test fun peerValuesComeFromTheBeforeSnapshotBeforeItsHandlesAreReleased() {
        val reader = Reader()
        val before = String("before values".toCharArray())
        val after = String(before.toCharArray())
        reader.stateAt = { State(it, fingerprint().copy(nodeValues = if (it == 1) before else after)) }
        val result = reader.capture().read(1000) { assertTrue(reader.releasedStates.isEmpty()); it.fingerprint.nodeValues }
        assertSame(before, result.peer)
        assertSame(after, result.state.fingerprint.nodeValues)
        assertEquals(listOf(1), reader.releasedStates)
    }

    @Test fun projectionFailuresReleaseBothSnapshotsAndImage() {
        val reader = Reader()
        val failure = IllegalArgumentException("projection failed")
        assertSame(failure, assertThrows(failure.javaClass) { reader.capture().read<String>(1000) { throw failure } })
        assertEquals(listOf(1, 2), reader.releasedStates)
        assertEquals(listOf(1), reader.releasedImages)
    }

    @Test fun cancellationAndInterruptedWaitsDoNotRetainCapturedResources() {
        for (failure in listOf(InterruptedException("read interrupted"), java.util.concurrent.CancellationException("read cancelled"))) {
            val reader = Reader()
            reader.stateAt = { if (it == 2) throw StableCapture.Changed() else State(it, fingerprint()) }
            reader.await = { throw failure }
            assertSame(failure, assertThrows(failure.javaClass) { reader.read() })
            assertEquals(listOf(1), reader.releasedStates)
            assertEquals(listOf(1), reader.releasedImages)
        }
    }
}
