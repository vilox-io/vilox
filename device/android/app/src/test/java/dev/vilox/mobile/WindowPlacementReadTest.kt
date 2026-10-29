package dev.vilox.mobile

import org.junit.Assert.*
import org.junit.Test

class WindowPlacementReadTest {
    private fun placement(left: Int = 0) = CaptureWindowPlacement("dev.vilox.fixture", 7,
        listOf(left, 0, 1080, 2400), emptyList())

    @Test fun enteringWindowIsNotAcceptedWhileItsPlacementMovesBetweenDisplayFrames() {
        var time = 0L
        var frames = 0
        val positions = listOf(921, 700, 400, 0, 0)
        val reader = WindowPlacementRead({ time }) { remaining ->
            assertEquals(100L - time, remaining)
            time += 16
            frames++
        }
        assertEquals(placement(), reader.read(100) { placement(positions[frames]) })
        assertEquals(4, frames)
        assertEquals(64L, time)
    }

    @Test fun stationaryWindowNeedsOneFrameAndDoesNotWaitForItsContentToStopChanging() {
        var time = 0L
        var contentUpdates = 0
        val reader = WindowPlacementRead({ time }) { time += 16 }
        assertEquals(placement(), reader.read(100) { contentUpdates++; placement() })
        assertEquals(2, contentUpdates)
        assertEquals(16L, time)
    }

    @Test fun continuousMotionCannotExtendTheOriginalCaptureDeadline() {
        var time = 0L
        val reader = WindowPlacementRead({ time }) { remaining -> time += minOf(16, remaining) }
        assertThrows(StableCapture.Unavailable::class.java) { reader.read(35) { placement(time.toInt()) } }
        assertEquals(35L, time)
    }

    @Test fun anExpiredReadDoesNotAcceptASecondSampleOrRequestAnotherFrame() {
        var time = 0L
        var samples = 0
        var frames = 0
        val reader = WindowPlacementRead({ time }) { time += it; frames++ }
        assertThrows(StableCapture.Unavailable::class.java) { reader.read(35) { samples++; placement() } }
        assertEquals(1, samples)
        assertEquals(1, frames)
    }

    @Test fun cancellationPropagatesWithoutAnotherReadOrFrame() {
        var samples = 0
        val cancelled = java.util.concurrent.CancellationException("capture cancelled")
        val reader = WindowPlacementRead({ 0L }) { throw cancelled }
        assertSame(cancelled, assertThrows(cancelled.javaClass) { reader.read(35) { samples++; placement() } })
        assertEquals(1, samples)
    }
}
