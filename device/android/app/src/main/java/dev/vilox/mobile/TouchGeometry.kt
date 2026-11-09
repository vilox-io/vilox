package dev.vilox.mobile

/** Default-display coordinates retained by an admitted pointer operation. */
internal data class InputDisplayGeometry(val rotation: Int, val width: Int, val height: Int) {
    fun json() = org.json.JSONObject().put("rotation", rotation).put("width", width).put("height", height)
}

/** Private input geometry, separate from a node's native visible state and public bounds. */
internal data class TouchRect(val left: Int, val top: Int, val right: Int, val bottom: Int) {
    val nonempty: Boolean get() = right > left && bottom > top
    val area: Long get() = (right.toLong() - left) * (bottom.toLong() - top)
    fun contains(x: Double, y: Double): Boolean = x.isFinite() && y.isFinite() &&
        x >= left && x < right && y >= top && y < bottom
    fun intersect(other: TouchRect): TouchRect? = TouchRect(maxOf(left, other.left), maxOf(top, other.top),
        minOf(right, other.right), minOf(bottom, other.bottom)).takeIf { it.nonempty }
    fun subtract(other: TouchRect): List<TouchRect> {
        val cut = intersect(other) ?: return listOf(this)
        return listOf(TouchRect(left, top, right, cut.top), TouchRect(left, cut.bottom, right, bottom),
            TouchRect(left, cut.top, cut.left, cut.bottom), TouchRect(cut.right, cut.top, right, cut.bottom))
            .filter { it.nonempty }
    }
    fun center(): Pair<Float, Float> = (left + (right.toLong() - left) / 2.0).toFloat() to
        (top + (bottom.toLong() - top) / 2.0).toFloat()
    fun toArray(): IntArray = intArrayOf(left, top, right, bottom)
}

/** A window's exact touchable union minus all windows above it on the same display.
 * API 29 bounds may conservatively block an input, but cannot prove the owned union. */
internal class TouchGeometry(
    private val windowId: Int,
    windows: List<CaptureWindow>,
    width: Int,
    height: Int,
) {
    private data class RoutingWindow(val id: Int, val type: Int, val layer: Int, val display: Int,
                                     val bounds: List<Int>, val region: List<TouchRect>, val exact: Boolean)
    private fun routingWindows(windows: List<CaptureWindow>): List<RoutingWindow>? {
        if (windows.size !in 1..128 || windows.map { it.id }.distinct().size != windows.size) return null
        val owner = windows.singleOrNull { it.id == windowId } ?: return null
        return windows.filter { it.id == owner.id || it.displayId == owner.displayId && it.layer >= owner.layer }
            .map { RoutingWindow(it.id, it.type, it.layer, it.displayId, it.bounds, it.touchRegion, it.exactTouchRegion) }
            .sortedBy { it.id }
    }
    private val routing = routingWindows(windows)
    private val reachable: List<TouchRect>
    init {
        require(width > 0 && height > 0 && windows.size in 1..128)
        require(windows.map { it.id }.distinct().size == windows.size)
        require(windows.all { window -> window.touchRegion.size <= 1024 && window.touchRegion.all { it.nonempty } })
        val owner = windows.single { it.id == windowId }
        NativePreflight.require(owner.exactTouchRegion && owner.touchRegion.isNotEmpty(), NativePreflight.Code.OWNED_TOUCH_REGION_UNAVAILABLE)
        // Screenshot and the current injection sink both address the default display.
        NativePreflight.require(owner.displayId == 0, NativePreflight.Code.INPUT_DISPLAY_UNAVAILABLE)
        val viewport = TouchRect(0, 0, width, height)
        var remaining = owner.touchRegion.mapNotNull { it.intersect(viewport) }
        var work = 0
        // Equal layers provide no ordering proof, so overlapping foreign windows
        // conservatively block too. Windows on other displays cannot intercept.
        for (blocker in windows.filter { it.id != owner.id && it.displayId == owner.displayId && it.layer >= owner.layer }) {
            for (rectangle in blocker.touchRegion) {
                work += remaining.size
                require(work <= 100000) { "touch region exceeds budget" }
                remaining = remaining.flatMap { it.subtract(rectangle) }
                require(remaining.size <= 4096) { "touch region exceeds budget" }
            }
        }
        reachable = remaining
    }

    fun requireUnchanged(current: List<CaptureWindow>) {
        // Only the owned window and possible interceptors participate in touch
        // routing. Titles, accessibility focus and windows below the target do
        // not move a touch; native node identity and state are checked separately.
        NativePreflight.require(routing == routingWindows(current), NativePreflight.Code.TOUCH_WINDOWS_CHANGED)
    }

    fun contains(x: Double, y: Double): Boolean = reachable.any { it.contains(x, y) }

    /** Explicit coordinates are never silently relocated. Selector centers may move only
     * inside the same already-proven native node and one reachable rectangle. */
    fun target(bounds: TouchRect, center: Pair<Double, Double>? = null): TouchRect {
        require(bounds.nonempty)
        val parts = reachable.mapNotNull { it.intersect(bounds) }
        require(parts.isNotEmpty()) { "target is covered" }
        if (center != null) return parts.firstOrNull { it.contains(center.first, center.second) &&
            it.contains(center.first.toFloat().toDouble(), center.second.toFloat().toDouble()) }
            ?: error("explicit target point is covered")
        val original = bounds.center()
        return parts.firstOrNull { it.contains(original.first.toDouble(), original.second.toDouble()) }
            ?: parts.maxBy { it.area }
    }

    fun point(bounds: TouchRect): Pair<Float, Float> {
        val original = bounds.center()
        val safe = target(bounds)
        return if (safe.contains(original.first.toDouble(), original.second.toDouble())) original else safe.center()
    }

    fun at(x: Double, y: Double): TouchRect {
        require(x.isFinite() && y.isFinite())
        // MotionEvent uses floats. A double just below an edge can round onto
        // an intercepted pixel, so both the requested and emitted point count.
        return reachable.firstOrNull { it.contains(x, y) && it.contains(x.toFloat().toDouble(), y.toFloat().toDouble()) }
            ?: error("input point is covered")
    }

    fun requirePath(from: Pair<Float, Float>, to: Pair<Float, Float>) {
        NativePreflight.require(contains(from.first.toDouble(), from.second.toDouble()), NativePreflight.Code.GESTURE_START_COVERED)
        NativePreflight.require(contains(to.first.toDouble(), to.second.toDouble()), NativePreflight.Code.GESTURE_END_COVERED)
        // Match the existing executor's ten emitted MotionEvent positions.
        for (index in 1..10) {
            val fraction = index / 10f
            NativePreflight.require(contains((from.first + (to.first - from.first) * fraction).toDouble(),
                (from.second + (to.second - from.second) * fraction).toDouble()), NativePreflight.Code.GESTURE_PATH_COVERED)
        }
    }
}
