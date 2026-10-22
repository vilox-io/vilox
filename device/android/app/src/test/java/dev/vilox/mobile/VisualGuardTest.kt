package dev.vilox.mobile

import org.junit.Assert.*
import org.junit.Test

class VisualGuardTest {
    @Test fun physicalEdgesAreExactAndTapMustBeInsideWithoutClipping() {
        assertEquals(VisualGuard(1, 2, 4, 5), VisualGuard.region(listOf(1, 2, 4, 5), 6, 6, 3.5, 4.5))
        for (edges in listOf(listOf(-1, 2, 4, 5), listOf(1, 2, 7, 5), listOf(1, 2, 1, 5), listOf(1, 2, 4), listOf(1, 2.5, 4, 5), listOf(1, Double.NaN, 4, 5))) {
            assertThrows(IllegalArgumentException::class.java) { VisualGuard.region(edges, 6, 6, 2.0, 3.0) }
        }
        assertThrows(IllegalArgumentException::class.java) { VisualGuard.region(listOf(1, 2, 4, 5), 6, 6, 4.0, 3.0) }
        assertThrows(IllegalArgumentException::class.java) { VisualGuard.region(listOf(1, 2, 4, 5), 6, 6, Math.nextDown(4.0), 3.0) }
    }

    @Test fun onlyGuardedPixelsAreComparedAndAnyChangeRejectsBeforeInput() {
        val guard = VisualGuard.region(listOf(1, 1, 4, 3), 5, 5, 2.0, 2.0)
        val source = intArrayOf(10, 20, 30)
        var rows = 0
        assertTrue(guard.unchanged({ _, row -> source.copyInto(row) }, { _, row -> rows++; source.copyInto(row) }))
        assertEquals(2, rows)
        assertFalse(guard.unchanged({ _, row -> source.copyInto(row) }, { y, row -> source.copyInto(row); if (y == 2) row[2]++ }))
    }
}
