package dev.vilox.mobile

import org.junit.Assert.*
import org.junit.Test

class TouchGeometryTest {
    private val screen = TouchRect(0, 0, 320, 640)
    private fun window(id: Int = 7, layer: Int = 21, display: Int = 0,
                       region: List<TouchRect> = listOf(screen), exact: Boolean = true) =
        CaptureWindow(id, 1, layer, null, emptyList(), screen.toArray().toList(), true, true, false, "Demo",
            display, region, exact)
    private fun geometry(vararg other: CaptureWindow, owner: CaptureWindow = window()) =
        TouchGeometry(owner.id, listOf(owner) + other, 320, 640)
    private fun rejects(code: NativePreflight.Code, work: () -> Unit) {
        val rejected = assertThrows(NativePreflight.Rejected::class.java) {
            NativePreflight.stage(NativePreflight.Code.GEOMETRY, work)
        }
        assertEquals(code, rejected.code)
        assertEquals(if (code == NativePreflight.Code.TOUCH_WINDOWS_CHANGED) "NATIVE_TARGET_CHANGED" else "operation_preflight_rejected:${code.name.lowercase()}", NativePreflight.terminalBasis(rejected))
    }

    @Test fun partiallyCoveredSubmitUsesTheSameNodesReachablePart() {
        // Actual acceptance: native bounds remained visible, but its old center
        // (160,406) was inside LatinIME's separate touchable region at y=394.
        val submit = TouchRect(20, 382, 300, 430)
        val geometry = geometry(window(9, 131, region = listOf(TouchRect(0, 394, 320, 640))))
        assertFalse(geometry.contains(160.0, 406.0))
        assertEquals(TouchRect(20, 382, 300, 394), geometry.target(submit))
        assertEquals(160f to 388f, geometry.point(submit))
        assertTrue(submit.contains(geometry.point(submit).first.toDouble(), geometry.point(submit).second.toDouble()))
    }

    @Test fun uncoveredNodeKeepsItsOriginalCenterAndBounds() {
        val bounds = TouchRect(20, 382, 300, 430)
        assertEquals(bounds, geometry().target(bounds))
        assertEquals(160f to 406f, geometry().point(bounds))
    }

    @Test fun fullyCoveredTargetAndExplicitCoveredPointRejectWithoutRelocation() {
        val bounds = TouchRect(20, 382, 300, 430)
        val covered = geometry(window(9, 131))
        assertThrows(IllegalArgumentException::class.java) { covered.point(bounds) }
        val partial = geometry(window(9, 131, region = listOf(TouchRect(0, 394, 320, 640))))
        assertThrows(IllegalStateException::class.java) { partial.target(bounds, 160.0 to 406.0) }
        assertThrows(IllegalStateException::class.java) { partial.at(160.0, 406.0) }
        assertEquals(TouchRect(20, 382, 300, 394), partial.target(bounds, 160.0 to 388.0))
    }

    @Test fun ownedRegionHolesAreNotFilledByTheirBoundingRectangle() {
        val ring = listOf(TouchRect(0, 0, 320, 200), TouchRect(0, 200, 100, 440),
            TouchRect(220, 200, 320, 440), TouchRect(0, 440, 320, 640))
        val geometry = geometry(owner = window(region = ring))
        assertFalse(geometry.contains(160.0, 320.0))
        assertThrows(IllegalArgumentException::class.java) { geometry.target(TouchRect(110, 210, 210, 430)) }
        val selected = geometry.point(TouchRect(20, 150, 300, 490))
        assertTrue(geometry.contains(selected.first.toDouble(), selected.second.toDouble()))
    }

    @Test fun blockerHolesRemainReachableAndMultipleBlockersAreSubtracted() {
        val ring = listOf(TouchRect(0, 0, 320, 200), TouchRect(0, 200, 100, 440),
            TouchRect(220, 200, 320, 440), TouchRect(0, 440, 320, 640))
        val geometry = geometry(window(9, 22, region = ring),
            window(10, 23, region = listOf(TouchRect(100, 200, 160, 440))))
        assertFalse(geometry.contains(130.0, 320.0))
        assertTrue(geometry.contains(180.0, 320.0))
        assertEquals(TouchRect(160, 200, 220, 440), geometry.at(180.0, 320.0))
    }

    @Test fun onlySameDisplayEqualOrHigherLayersCanBlock() {
        val bounds = TouchRect(20, 382, 300, 430)
        assertEquals(bounds, geometry(window(9, 20)).target(bounds))
        assertEquals(bounds, geometry(window(9, 131, display = 1)).target(bounds))
        assertThrows(IllegalArgumentException::class.java) { geometry(window(9, 21)).target(bounds) }
        rejects(NativePreflight.Code.INPUT_DISPLAY_UNAVAILABLE) { geometry(owner = window(display = 1)) }
    }

    @Test fun unknownOwnedRegionRejectsButApproximateForeignBoundsOnlyOverBlock() {
        rejects(NativePreflight.Code.OWNED_TOUCH_REGION_UNAVAILABLE) { geometry(owner = window(exact = false)) }
        val geometry = geometry(window(9, 22, region = listOf(TouchRect(0, 394, 320, 640)), exact = false))
        assertTrue(geometry.contains(160.0, 388.0))
        assertFalse(geometry.contains(160.0, 406.0))
    }

    @Test fun missingDuplicateOrEmptyOwnerAndMalformedRegionsReject() {
        assertThrows(NoSuchElementException::class.java) { TouchGeometry(99, listOf(window()), 320, 640) }
        assertThrows(IllegalArgumentException::class.java) { geometry(window()) }
        rejects(NativePreflight.Code.OWNED_TOUCH_REGION_UNAVAILABLE) { geometry(owner = window(region = emptyList())) }
        for (rectangle in listOf(TouchRect(20, 20, 20, 30), TouchRect(30, 20, 20, 30)))
            assertThrows(IllegalArgumentException::class.java) { geometry(owner = window(region = listOf(rectangle))) }
        assertThrows(IllegalArgumentException::class.java) { TouchGeometry(7, emptyList(), 320, 640) }
        assertThrows(IllegalArgumentException::class.java) { TouchGeometry(7, listOf(window()), 0, 640) }
    }

    @Test fun coordinatesAreFiniteAndInsideTheActualClippedRegion() {
        val geometry = geometry(owner = window(region = listOf(TouchRect(-100, -100, 400, 700))))
        assertEquals(screen, geometry.at(0.0, 0.0))
        assertTrue(geometry.contains(319.5, 639.5))
        for (point in listOf(Double.NaN to 0.0, Double.POSITIVE_INFINITY to 0.0, 0.0 to Double.NEGATIVE_INFINITY,
            -0.5 to 0.0, 320.0 to 0.0, 0.0 to 640.0)) {
            assertFalse(geometry.contains(point.first, point.second))
            assertThrows(RuntimeException::class.java) { geometry.at(point.first, point.second) }
        }
        for (rectangle in listOf(TouchRect(20, 20, 20, 30), TouchRect(30, 20, 20, 30), TouchRect(-20, -20, -1, -1)))
            assertThrows(IllegalArgumentException::class.java) { geometry.target(rectangle) }
        assertThrows(IllegalStateException::class.java) { geometry.target(screen, Double.NaN to 100.0) }
    }

    @Test fun layerDisplayAndExactTouchableUnionChangesInvalidateCapturedGeometry() {
        val owner = window()
        val geometry = geometry()
        geometry.requireUnchanged(listOf(owner.copy()))
        for (changed in listOf(owner.copy(layer = 22), owner.copy(displayId = 1),
            owner.copy(touchRegion = listOf(TouchRect(0, 0, 320, 394))), owner.copy(exactTouchRegion = false)))
            rejects(NativePreflight.Code.TOUCH_WINDOWS_CHANGED) { geometry.requireUnchanged(listOf(changed)) }
        rejects(NativePreflight.Code.TOUCH_WINDOWS_CHANGED) { geometry.requireUnchanged(listOf(owner, window(9, 131))) }
    }

    @Test fun unrelatedWindowMetadataDoesNotChangeTouchRouting() {
        val owner = window()
        val keyboard = window(9, 131, region = listOf(TouchRect(0, 394, 320, 640)))
        val lower = window(10, 20)
        val otherDisplay = window(11, 200, display = 1)
        val geometry = geometry(keyboard, lower, otherDisplay)
        geometry.requireUnchanged(listOf(
            keyboard.copy(title = "Keyboard", focused = false, accessibilityFocused = true),
            owner.copy(title = "Updated title", active = false, focused = false,
                accessibilityFocused = true, parentId = 10, childIds = listOf(9)),
            lower.copy(layer = 19, bounds = listOf(0, 0, 100, 100)),
        ))
        geometry.requireUnchanged(listOf(owner, keyboard))
        // A formerly lower or other-display window becoming an interceptor is
        // still a real routing change, even if its title/focus did not change.
        rejects(NativePreflight.Code.TOUCH_WINDOWS_CHANGED) {
            geometry.requireUnchanged(listOf(owner, keyboard, lower.copy(layer = 22)))
        }
        rejects(NativePreflight.Code.TOUCH_WINDOWS_CHANGED) {
            geometry.requireUnchanged(listOf(owner, keyboard, otherDisplay.copy(displayId = 0)))
        }
    }

    @Test fun gestureChecksTheActualEmittedPositionsAndFloatRounding() {
        val geometry = geometry(window(9, 22, region = listOf(TouchRect(140, 200, 180, 440))))
        assertTrue(geometry.contains(20.0, 320.0))
        assertTrue(geometry.contains(300.0, 320.0))
        rejects(NativePreflight.Code.GESTURE_PATH_COVERED) { geometry.requirePath(20f to 320f, 300f to 320f) }
        geometry.requirePath(20f to 100f, 300f to 100f)
        rejects(NativePreflight.Code.GESTURE_START_COVERED) { geometry.requirePath(Float.NaN to 100f, 300f to 100f) }
        assertThrows(IllegalStateException::class.java) { geometry.at(320.0 - 1e-9, 100.0) }
        assertThrows(IllegalStateException::class.java) { geometry.at(140.0 - 1e-9, 320.0) }
        assertThrows(IllegalStateException::class.java) { geometry.target(screen, 140.0 - 1e-9 to 320.0) }
    }

    @Test fun gestureDiagnosticsSeparateCoveredStartEndAndIntermediatePath() {
        val keyboard = geometry(window(9, 131, region = listOf(TouchRect(0, 394, 320, 640))))
        rejects(NativePreflight.Code.GESTURE_START_COVERED) { keyboard.requirePath(160f to 512f, 160f to 128f) }
        rejects(NativePreflight.Code.GESTURE_END_COVERED) { keyboard.requirePath(160f to 128f, 160f to 512f) }
        val hole = geometry(window(9, 22, region = listOf(TouchRect(140, 200, 180, 440))))
        rejects(NativePreflight.Code.GESTURE_PATH_COVERED) { hole.requirePath(20f to 320f, 300f to 320f) }
        keyboard.requirePath(160f to 380f, 160f to 128f)
    }

    @Test fun rectangleSubtractionNeverIncludesTheCutOrDropsAnUncoveredPixel() {
        val original = TouchRect(0, 0, 12, 12)
        for (cut in listOf(TouchRect(3, 4, 8, 10), TouchRect(-3, -3, 5, 5), TouchRect(8, 8, 20, 20),
            TouchRect(12, 0, 15, 12), TouchRect(-1, -1, 13, 13))) {
            val parts = original.subtract(cut)
            for (y in 0 until 12) for (x in 0 until 12) {
                val matches = parts.count { it.contains(x + 0.5, y + 0.5) }
                assertEquals(if (cut.contains(x + 0.5, y + 0.5)) 0 else 1, matches)
            }
        }
    }

    @Test fun malformedWindowAndRegionCountsCannotCreateUnboundedGeometry() {
        assertThrows(IllegalArgumentException::class.java) {
            TouchGeometry(0, (0..128).map { window(it) }, 320, 640)
        }
        assertThrows(IllegalArgumentException::class.java) {
            geometry(owner = window(region = List(1025) { screen }))
        }
        assertThrows(IllegalArgumentException::class.java) {
            // Valid counts can still multiply into excessive rectangle work.
            geometry(window(9, 22, region = List(100) { TouchRect(400, 0, 401, 640) }),
                owner = window(region = List(1024) { screen }))
        }
    }
}
