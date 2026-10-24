package dev.vilox.mobile

/** Only reads are repeated. A changing capture never admits or repeats an input. */
internal class StableCapture<Geometry : Any, State : Any, Image : Any>(
    private val now: () -> Long,
    private val wait: (Long) -> Unit,
    private val probe: (Long) -> Geometry,
    private val geometry: (State) -> Geometry,
    private val sample: (Long) -> State,
    private val screenshot: () -> Image,
    private val same: (State, State) -> Boolean,
    private val releaseGeometry: (Geometry) -> Unit,
    private val releaseState: (State) -> Unit,
    private val releaseImage: (Image) -> Unit,
) {
    class Changed : IllegalStateException("NATIVE_CAPTURE_CHANGED")
    class Unavailable : IllegalStateException("NATIVE_CAPTURE_NOT_STABLE")
    data class Result<State, Image, Peer>(val state: State, val image: Image, val peer: Peer)

    fun <Peer : Any> read(timeoutMillis: Long, projectBefore: (State) -> Peer): Result<State, Image, Peer> {
        require(timeoutMillis in 1..5000)
        val deadline = now() + timeoutMillis
        fun remaining(): Long = (deadline - now()).also { if (it <= 0) throw Unavailable() }
        while (now() < deadline) {
            var previous: Geometry? = null
            var before: State? = null
            var after: State? = null
            var image: Image? = null
            var accepted = false
            try {
                previous = probe(remaining())
                var stableSince = now()
                // A matching pair in one instant can still be an animation plateau.
                // Establish a bounded geometry interval before paying for a screenshot.
                while (true) {
                    remaining()
                    val stableFor = now() - stableSince
                    if (stableFor >= 100) break
                    wait(minOf(25, 100 - stableFor, remaining()))
                    val current = probe(remaining())
                    val older = checkNotNull(previous)
                    previous = current
                    val unchanged = try { older == current } finally { releaseGeometry(older) }
                    remaining()
                    if (!unchanged) stableSince = now()
                }
                before = sample(remaining())
                remaining()
                if (previous != geometry(before)) continue
                image = screenshot()
                after = sample(remaining())
                remaining()
                if (same(before, after)) {
                    // Freeze only the accepted before sample's value evidence;
                    // its native handles are still released by this scope.
                    val peer = projectBefore(before)
                    accepted = true
                    return Result(after, image, peer)
                }
            } catch (_: Changed) {
                // A disappeared native node/window is a failed read, never a
                // terminal receipt or permission to operate against its alias.
                // Immediate platform read failures must not spin through the budget.
                wait(minOf(25, remaining()))
            } finally {
                previous?.let(releaseGeometry)
                before?.let(releaseState)
                if (!accepted) {
                    after?.let(releaseState)
                    image?.let(releaseImage)
                }
            }
        }
        throw Unavailable()
    }
}

internal data class CaptureWindow(
    val id: Int,
    val type: Int,
    val layer: Int,
    val parentId: Int?,
    val childIds: List<Int>,
    val bounds: List<Int>,
    val active: Boolean,
    val focused: Boolean,
    val accessibilityFocused: Boolean,
    val title: String?,
    val displayId: Int,
    val touchRegion: List<TouchRect>,
    val exactTouchRegion: Boolean,
) {
    fun geometry() = WindowGeometry(id, type, layer, parentId, childIds, bounds, displayId, touchRegion, exactTouchRegion)
}

/** Text, titles, focus and accessibility events do not establish geometric motion. */
internal data class WindowGeometry(
    val id: Int,
    val type: Int,
    val layer: Int,
    val parentId: Int?,
    val childIds: List<Int>,
    val bounds: List<Int>,
    val displayId: Int,
    val touchRegion: List<TouchRect>,
    val exactTouchRegion: Boolean,
)

internal data class NodeGeometry(val bounds: List<Int>, val visible: Boolean)

/** Native handles remain live while compared; each probe's owner releases them. */
internal data class CaptureGeometry<Node : Any>(
    val epoch: String,
    val app: String,
    val activeWindowId: Int,
    val windows: List<WindowGeometry>,
    val nodes: Map<String, NodeGeometry>,
    val nodeIdentities: Map<String, Node>,
)

/** Native target equality carries window/source-node identity, separately from values. */
internal data class CaptureFingerprint(
    val epoch: String,
    val app: String,
    val activeWindowId: Int,
    val eventGeneration: Long,
    val windows: List<CaptureWindow>,
    val nodeValues: String,
    val nodeIdentities: Map<String, Any>,
)
