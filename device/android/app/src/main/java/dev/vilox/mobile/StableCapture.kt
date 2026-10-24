package dev.vilox.mobile

/** Only reads are repeated. A changing capture never admits or repeats an input. */
internal class StableCapture<State : Any, Image : Any>(
    private val now: () -> Long,
    private val wait: (Long) -> Unit,
    private val sample: (Long) -> State,
    private val screenshot: () -> Image,
    private val same: (State, State) -> Boolean,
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
            var before: State? = null
            var after: State? = null
            var image: Image? = null
            var accepted = false
            try {
                before = sample(remaining())
                remaining()
                image = screenshot()
                remaining()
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
                // Only this read is retried. No input is admitted here.
            } finally {
                before?.let(releaseState)
                if (!accepted) {
                    after?.let(releaseState)
                    image?.let(releaseImage)
                }
            }
            // Yield after a changed capture, without adding a quiet interval
            // to successful reads. Locator actionability owns target stability.
            wait(minOf(25, remaining()))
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
)

/** Native target equality carries window/source-node identity, separately from values. */
internal data class CaptureFingerprint(
    val sessionId: String,
    val app: String,
    val activeWindowId: Int,
    val eventGeneration: Long,
    val windows: List<CaptureWindow>,
    val nodeValues: String,
    val nodeIdentities: Map<String, Any>,
)
