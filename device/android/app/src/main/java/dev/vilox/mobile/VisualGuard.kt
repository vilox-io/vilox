package dev.vilox.mobile

/** Physical pixels with exclusive right/bottom edges; no clipping or tolerance. */
internal data class VisualGuard(val left: Int, val top: Int, val right: Int, val bottom: Int) {
    companion object {
        fun region(values: List<Number>, width: Int, height: Int, x: Double, y: Double): VisualGuard {
            require(values.size == 4 && width > 0 && height > 0)
            val edges = values.map { it.toDouble() }
            require(edges.all { it.isFinite() && it >= 0 && it <= Int.MAX_VALUE && it == it.toInt().toDouble() })
            val region = VisualGuard(edges[0].toInt(), edges[1].toInt(), edges[2].toInt(), edges[3].toInt())
            require(region.right > region.left && region.bottom > region.top && region.right <= width && region.bottom <= height)
            require(x.isFinite() && y.isFinite() && x >= region.left && x < region.right && y >= region.top && y < region.bottom)
            require(x.toFloat().toDouble() >= region.left && x.toFloat().toDouble() < region.right &&
                y.toFloat().toDouble() >= region.top && y.toFloat().toDouble() < region.bottom)
            return region
        }
    }

    /** Two bounded rows, independent of guarded area. Readers fill every pixel. */
    fun unchanged(source: (Int, IntArray) -> Unit, live: (Int, IntArray) -> Unit): Boolean {
        val before = IntArray(right - left)
        val after = IntArray(right - left)
        for (y in top until bottom) {
            source(y, before)
            live(y, after)
            if (!before.contentEquals(after)) return false
        }
        return true
    }
}
