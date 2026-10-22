package dev.vilox.mobile

import org.junit.Assert.*
import org.junit.Test

class NativeCaptureTest {
    @Test fun visibleScreenIntersectionPreservesItsActualEdges() {
        assertEquals(CaptureBounds.Region(0, 10, 120, 640, true),
            CaptureBounds.clip(-40, 10, 120, 710, 320, 640, true))
        assertEquals(CaptureBounds.Region(20, 101, 300, 149, true),
            CaptureBounds.clip(20, 101, 300, 149, 320, 640, true))
    }

    @Test fun offscreenOrZeroAreaCannotRemainVisibleDuringAppTransition() {
        assertEquals(CaptureBounds.Region(320, 101, 320, 149, false),
            CaptureBounds.clip(340, 101, 620, 149, 320, 640, true))
        assertEquals(CaptureBounds.Region(20, 640, 300, 640, false),
            CaptureBounds.clip(20, 748, 300, 767, 320, 640, true))
        assertFalse(CaptureBounds.clip(20, 100, 20, 140, 320, 640, true).visible)
    }

    @Test fun invertedAccessibilityRegionStaysEmptyInsteadOfBecomingAHittableBox() {
        assertEquals(CaptureBounds.Region(320, 133, 320, 133, false),
            CaptureBounds.clip(500, 133, 300, 413, 320, 640, true))
        assertEquals(CaptureBounds.Region(20, 413, 20, 413, false),
            CaptureBounds.clip(20, 413, 300, 133, 320, 640, true))
    }

    @Test fun validGeometryDoesNotOverrideNativeInvisibility() {
        assertFalse(CaptureBounds.clip(20, 100, 300, 200, 320, 640, false).visible)
    }
}
