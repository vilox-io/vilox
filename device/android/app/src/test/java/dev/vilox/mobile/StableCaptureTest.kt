package dev.vilox.mobile

import java.util.IdentityHashMap
import org.junit.Assert.*
import org.junit.Test

class StableCaptureTest {
    private val root = Any()
    private val window = CaptureWindow(7, 1, 0, null, emptyList(), listOf(0, 0, 320, 640), true, true, false, "Demo",
        0, listOf(TouchRect(0, 0, 320, 640)), true)
    private fun fingerprint() = CaptureFingerprint("11", "dev.vilox.demo", 7, 42, listOf(window),
        "text=Vilox;bounds=20,382,300,430;visible=true;focused=false;checked=false", mapOf("0" to root))
    private fun geometry(fp: CaptureFingerprint = fingerprint()) = CaptureGeometry(
        fp.epoch, fp.app, fp.activeWindowId, fp.windows.map { it.geometry() },
        mapOf("0" to NodeGeometry(listOf(20, 382, 300, 430), true)), fp.nodeIdentities)
    private data class State(val handle: Int, val fingerprint: CaptureFingerprint, val geometry: CaptureGeometry<Any>)

    private inner class Reader {
        var time = 0L
        var probes = 0
        var states = 0
        var images = 0
        var probeAt: (Long, Int) -> CaptureGeometry<Any> = { _, _ -> geometry() }
        var stateAt: (Int) -> State = { State(it, fingerprint(), geometry()) }
        var imageAt: (Int) -> Int = { it }
        var await: (Long) -> Unit = { time += it }
        val probeTimes = mutableListOf<Long>()
        val imageTimes = mutableListOf<Long>()
        val releasedGeometry = mutableListOf<Int>()
        val releasedStates = mutableListOf<Int>()
        val releasedImages = mutableListOf<Int>()
        val geometryOwners = IdentityHashMap<CaptureGeometry<Any>, Int>()

        fun capture() = StableCapture(
            now = { time },
            wait = { duration -> assertTrue(duration in 1..25); await(duration) },
            probe = { remaining ->
                assertTrue(remaining > 0)
                probeTimes.add(time)
                val value = probeAt(time, ++probes).copy()
                geometryOwners[value] = probes
                value
            },
            geometry = { state: State -> state.geometry },
            sample = { remaining -> assertTrue(remaining > 0); stateAt(++states) },
            screenshot = { imageTimes.add(time); imageAt(++images) },
            same = { before, after -> before.fingerprint == after.fingerprint },
            releaseGeometry = { releasedGeometry.add(geometryOwners.remove(it) ?: error("probe released twice")) },
            releaseState = { releasedStates.add(it.handle) },
            releaseImage = { releasedImages.add(it) },
        )
        fun read(timeout: Long = 1000) = capture().read(timeout) { it.fingerprint.nodeValues }
    }

    @Test fun equalSamplesInOneInstantDoNotEstablishTheGeometryInterval() {
        val reader = Reader()
        val result = reader.read()
        assertEquals(listOf(0L, 25L, 50L, 75L, 100L), reader.probeTimes)
        assertEquals(listOf(100L), reader.imageTimes)
        assertEquals(100L, reader.time)
        assertEquals(2, result.state.handle)
        assertEquals(listOf(1, 2, 3, 4, 5), reader.releasedGeometry)
        assertTrue(reader.geometryOwners.isEmpty())
        assertEquals(listOf(1), reader.releasedStates)
        assertTrue(reader.releasedImages.isEmpty())
    }

    @Test fun shortAnimationPlateauRestartsTheIntervalBeforeAnyImage() {
        val reader = Reader()
        val translated = geometry().copy(nodes = mapOf("0" to NodeGeometry(listOf(22, 382, 302, 430), true)))
        reader.probeAt = { time, _ -> if (time < 75) translated else geometry() }
        reader.read()
        assertEquals(listOf(175L), reader.imageTimes)
        assertEquals(8, reader.probes)
        assertEquals(1, reader.images)
        assertEquals((1..8).toList(), reader.releasedGeometry)
    }

    @Test fun windowNodeIdentityAndGeometryChangesRestartTheInterval() {
        val original = geometry()
        val changes = listOf(
            original.copy(epoch = "12"), original.copy(app = "other.app"), original.copy(activeWindowId = 9),
            original.copy(windows = listOf(window.copy(id = 9).geometry())),
            original.copy(windows = listOf(window.copy(childIds = listOf(8)).geometry())),
            original.copy(windows = listOf(window.copy(bounds = listOf(2, 0, 320, 640)).geometry())),
            original.copy(windows = listOf(window.copy(layer = 3).geometry())),
            original.copy(windows = listOf(window.copy(touchRegion = listOf(TouchRect(0, 0, 320, 394))).geometry())),
            original.copy(windows = listOf(window.copy(displayId = 2).geometry())),
            original.copy(nodeIdentities = mapOf("0" to Any())),
            original.copy(nodes = mapOf("0" to NodeGeometry(listOf(21, 382, 301, 430), true))),
            original.copy(nodes = mapOf("0" to NodeGeometry(listOf(20, 382, 300, 430), false))),
        )
        for (changed in changes) {
            val reader = Reader()
            reader.probeAt = { time, _ -> if (time < 50) original else changed }
            reader.stateAt = { State(it, fingerprint(), changed) }
            reader.read()
            assertEquals(listOf(150L), reader.imageTimes)
            assertTrue(reader.geometryOwners.isEmpty())
        }
    }

    @Test fun dynamicTextFocusTitlesAndEventsDoNotResetGeometryStability() {
        val initial = fingerprint()
        val changed = initial.copy(eventGeneration = 99, nodeValues = "text=ticking;focused=true",
            windows = listOf(window.copy(title = "changing title", active = false, focused = false, accessibilityFocused = true)))
        assertEquals(geometry(initial), geometry(changed))
        val reader = Reader()
        reader.probeAt = { _, index -> geometry(if (index % 2 == 0) changed else initial) }
        reader.stateAt = { State(it, changed, geometry(changed)) }
        reader.read()
        assertEquals(listOf(100L), reader.imageTimes)
        assertEquals(1, reader.images)
    }

    private fun rejectThenAccept(changed: CaptureFingerprint) {
        val reader = Reader()
        val initial = fingerprint()
        reader.probeAt = { _, _ -> geometry(if (reader.states < 2) initial else changed) }
        reader.stateAt = { State(it, if (it == 1) initial else changed, geometry(if (it == 1) initial else changed)) }
        val projected = mutableListOf<Int>()
        val result = reader.capture().read(1000) { projected.add(it.handle); it.fingerprint.nodeValues }
        assertEquals(4, result.state.handle)
        assertEquals(2, result.image)
        assertEquals(listOf(3), projected)
        assertSame(changed.nodeValues, result.peer)
        assertEquals(listOf(1, 2, 3), reader.releasedStates)
        assertEquals(listOf(1), reader.releasedImages)
        assertEquals((1..10).toList(), reader.releasedGeometry)
    }

    @Test fun screenshotStillRequiresCompleteWindowAndNativeIdentityBookends() {
        rejectThenAccept(fingerprint().copy(activeWindowId = 9, windows = listOf(window.copy(id = 9))))
        rejectThenAccept(fingerprint().copy(nodeIdentities = mapOf("0" to Any())))
        rejectThenAccept(fingerprint().copy(windows = listOf(window.copy(childIds = listOf(8)))))
        rejectThenAccept(fingerprint().copy(windows = listOf(window.copy(bounds = listOf(25, 0, 320, 640)))))
        rejectThenAccept(fingerprint().copy(windows = listOf(window.copy(layer = 3))))
        rejectThenAccept(fingerprint().copy(windows = listOf(window.copy(touchRegion = listOf(TouchRect(0, 0, 320, 394))))))
        rejectThenAccept(fingerprint().copy(windows = listOf(window.copy(displayId = 2))))
        rejectThenAccept(fingerprint().copy(windows = listOf(window.copy(focused = false))))
    }

    @Test fun fullValueGeometryVisibilityAndInputStateBookendsRemainRequired() {
        for (values in listOf("text=Vilox second", "bounds=45,382,320,430", "visible=false", "focused=true", "checked=true"))
            rejectThenAccept(fingerprint().copy(nodeValues = values))
        rejectThenAccept(fingerprint().copy(epoch = "12"))
        rejectThenAccept(fingerprint().copy(app = "other.app"))
        rejectThenAccept(fingerprint().copy(eventGeneration = 43))
    }

    @Test fun geometryChangeBetweenStableProbeAndFullBeforePreventsScreenshot() {
        val reader = Reader()
        val changed = geometry().copy(activeWindowId = 8)
        reader.probeAt = { _, _ -> if (reader.states == 0) geometry() else changed }
        reader.stateAt = { State(it, fingerprint(), changed) }
        val result = reader.read()
        assertEquals(3, result.state.handle)
        assertEquals(listOf(200L), reader.imageTimes)
        assertEquals(listOf(1, 2), reader.releasedStates)
        assertTrue(reader.releasedImages.isEmpty())
    }

    @Test fun repeatedGeometryChangesExhaustOneBudgetWithoutAnyImage() {
        val reader = Reader()
        reader.probeAt = { _, index -> geometry().copy(activeWindowId = index) }
        assertThrows(StableCapture.Unavailable::class.java) { reader.read(250) }
        assertEquals(250L, reader.time)
        assertEquals(10, reader.probes)
        assertEquals(0, reader.states)
        assertEquals(0, reader.images)
        assertEquals((1..10).toList(), reader.releasedGeometry)
        assertTrue(reader.geometryOwners.isEmpty())
    }

    @Test fun budgetShorterThanStableIntervalCannotReturnEarly() {
        val reader = Reader()
        assertThrows(StableCapture.Unavailable::class.java) { reader.read(80) }
        assertEquals(80L, reader.time)
        assertEquals(0, reader.images)
        assertEquals(0, reader.states)
        assertTrue(reader.geometryOwners.isEmpty())
    }

    @Test fun continuouslyDisappearingGeometryWaitsWithoutExtendingTheReadBudget() {
        val reader = Reader()
        reader.probeAt = { _, _ -> throw StableCapture.Changed() }
        assertThrows(StableCapture.Unavailable::class.java) { reader.read(250) }
        assertEquals(250L, reader.time)
        assertEquals((0L..225L step 25).toList(), reader.probeTimes)
        assertEquals(0, reader.states)
        assertEquals(0, reader.images)
        assertTrue(reader.geometryOwners.isEmpty())
    }

    @Test fun disappearingGeometryUsesOnlyRemainingBudgetWhenLessThanOnePollRemains() {
        val reader = Reader()
        reader.probeAt = { _, _ -> throw StableCapture.Changed() }
        assertThrows(StableCapture.Unavailable::class.java) { reader.read(12) }
        assertEquals(12L, reader.time)
        assertEquals(listOf(0L), reader.probeTimes)
        assertEquals(0, reader.states)
        assertEquals(0, reader.images)
    }

    @Test fun interruptedChangedWaitPropagatesAndReleasesAlreadyCapturedResources() {
        for (failure in listOf(InterruptedException("read interrupted"), java.util.concurrent.CancellationException("read cancelled"))) {
            val reader = Reader()
            reader.stateAt = { if (it == 2) throw StableCapture.Changed() else State(it, fingerprint(), geometry()) }
            reader.await = { if (reader.states > 0) throw failure else reader.time += it }
            val caught = assertThrows(failure.javaClass) { reader.read() }
            assertSame(failure, caught)
            assertEquals(2, reader.states)
            assertEquals(listOf(1), reader.releasedStates)
            assertEquals(listOf(1), reader.releasedImages)
            assertTrue(reader.geometryOwners.isEmpty())
        }
    }

    @Test fun lateFullReadReleasesBothSamplesAndImage() {
        val reader = Reader()
        reader.stateAt = { reader.time += 15; State(it, fingerprint(), geometry()) }
        assertThrows(StableCapture.Unavailable::class.java) { reader.read(130) }
        assertEquals(listOf(1, 2), reader.releasedStates)
        assertEquals(listOf(1), reader.releasedImages)
        assertTrue(reader.geometryOwners.isEmpty())
    }

    @Test fun disappearedGeometryProbeReleasesHandlesAndRestartsOnlyReads() {
        val reader = Reader()
        reader.probeAt = { _, index -> if (index == 3) throw StableCapture.Changed() else geometry() }
        reader.read()
        assertEquals(listOf(175L), reader.imageTimes)
        assertFalse(reader.releasedGeometry.contains(3))
        assertEquals(reader.probes - 1, reader.releasedGeometry.size)
        assertTrue(reader.geometryOwners.isEmpty())
    }

    @Test fun disappearedAfterNodeReleasesImageAndRetriesOnlyReads() {
        val reader = Reader()
        reader.stateAt = { if (it == 2) throw StableCapture.Changed() else State(it, fingerprint(), geometry()) }
        val result = reader.read()
        assertEquals(4, result.state.handle)
        assertEquals(listOf(1, 3), reader.releasedStates)
        assertEquals(listOf(1), reader.releasedImages)
        assertTrue(reader.geometryOwners.isEmpty())
    }

    @Test fun screenshotFailurePropagatesAndReleasesOwnedSamples() {
        val reader = Reader()
        val failure = IllegalStateException("screenshot unavailable")
        reader.imageAt = { throw failure }
        val caught = assertThrows(failure.javaClass) { reader.read() }
        assertSame(failure, caught)
        assertEquals(listOf(1), reader.releasedStates)
        assertTrue(reader.releasedImages.isEmpty())
        assertTrue(reader.geometryOwners.isEmpty())
    }

    @Test fun interruptedWaitReleasesGeometryBeforeFullCapture() {
        val reader = Reader()
        val failure = InterruptedException("read interrupted")
        reader.await = { throw failure }
        val caught = assertThrows(failure.javaClass) { reader.read() }
        assertSame(failure, caught)
        assertEquals(listOf(1), reader.releasedGeometry)
        assertEquals(0, reader.states)
        assertEquals(0, reader.images)
        assertTrue(reader.geometryOwners.isEmpty())
    }

    @Test fun acceptedPeerUsesBeforeValueAndTransfersOnlyAfterHandlesAndImage() {
        val reader = Reader()
        val beforeValues = String("independent before value".toCharArray())
        val afterValues = String(beforeValues.toCharArray())
        reader.stateAt = { State(it, fingerprint().copy(nodeValues = if (it == 1) beforeValues else afterValues), geometry()) }
        val result = reader.capture().read(1000) {
            assertEquals(1, it.handle)
            assertTrue(reader.releasedStates.isEmpty())
            it.fingerprint.nodeValues
        }
        assertSame(beforeValues, result.peer)
        assertNotSame(afterValues, result.peer)
        assertSame(afterValues, result.state.fingerprint.nodeValues)
        assertEquals(listOf(1), reader.releasedStates)
        assertTrue(reader.releasedImages.isEmpty())
        assertTrue(reader.geometryOwners.isEmpty())
    }

    @Test fun failedProjectionReleasesBothSamplesAndScreenshot() {
        for (failure in listOf(IllegalArgumentException("projection failed"),
                java.util.concurrent.CancellationException("read cancelled"), InterruptedException("read interrupted"))) {
            val reader = Reader()
            val caught = assertThrows(failure.javaClass) {
                reader.capture().read<String>(1000) {
                    assertEquals(1, it.handle)
                    assertTrue(reader.releasedStates.isEmpty())
                    throw failure
                }
            }
            assertSame(failure, caught)
            assertEquals(listOf(1, 2), reader.releasedStates)
            assertEquals(listOf(1), reader.releasedImages)
            assertTrue(reader.geometryOwners.isEmpty())
        }
    }

    @Test fun cancelledAfterSampleNeverProjectsOrRetainsScreenshot() {
        val reader = Reader()
        val failure = java.util.concurrent.CancellationException("sample cancelled")
        reader.stateAt = { if (it == 2) throw failure else State(it, fingerprint(), geometry()) }
        var projected = false
        val caught = assertThrows(failure.javaClass) {
            reader.capture().read(1000) { projected = true; it.fingerprint.nodeValues }
        }
        assertSame(failure, caught)
        assertFalse(projected)
        assertEquals(listOf(1), reader.releasedStates)
        assertEquals(listOf(1), reader.releasedImages)
        assertTrue(reader.geometryOwners.isEmpty())
    }
}
