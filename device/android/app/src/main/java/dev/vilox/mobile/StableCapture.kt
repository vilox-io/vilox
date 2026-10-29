package dev.vilox.mobile

import android.view.accessibility.AccessibilityEvent
import java.util.concurrent.atomic.AtomicLong

/** Selection offsets are not capture facts; input preflight reads the live caret. */
internal class CaptureGeneration {
    private val sequence = AtomicLong()
    fun get(): Long = sequence.get()
    fun record(eventType: Int): Boolean {
        if (eventType == AccessibilityEvent.TYPE_VIEW_TEXT_SELECTION_CHANGED) return false
        sequence.incrementAndGet()
        return true
    }
}

/** Resample only invalidated reads; successful reads never wait for a quiet interval. */
internal class CaptureRead(private val now: () -> Long, private val wait: (Long) -> Unit) {
    fun <Value> read(timeoutMillis: Long, sample: (() -> Long) -> Value): Value {
        require(timeoutMillis in 1..5000)
        val deadline = now() + timeoutMillis
        var lastChange: StableCapture.Changed? = null
        fun remaining(): Long = (deadline - now()).also { if (it <= 0) throw StableCapture.Unavailable(lastChange) }
        while (now() < deadline) {
            try {
                return sample(::remaining)
            } catch (change: StableCapture.Changed) {
                lastChange = change
                // Invalidated reads have no native effect. Transport, cancellation
                // and SDK errors propagate; only the next sample is attempted.
            }
            wait(minOf(25, remaining()))
        }
        throw StableCapture.Unavailable(lastChange)
    }
}

/** Window placement must agree across actual display frames before coordinates are read. */
internal class WindowPlacementRead(private val now: () -> Long, private val nextFrame: (Long) -> Unit) {
    fun read(timeoutMillis: Long, sample: () -> CaptureWindowPlacement): CaptureWindowPlacement {
        require(timeoutMillis in 1..5000)
        val deadline = now() + timeoutMillis
        fun remaining(): Long = (deadline - now()).also {
            if (it <= 0) throw StableCapture.Unavailable(StableCapture.Changed("window placement is changing"))
        }
        var before = sample()
        while (true) {
            nextFrame(remaining())
            remaining()
            val after = sample()
            remaining()
            if (before == after) return after
            before = after
        }
    }
}

internal data class CaptureWindowPlacement(val app: String, val windowId: Int, val bounds: List<Int>, val windows: List<CaptureWindow>)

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
    class Changed(reason: String = "NATIVE_CAPTURE_CHANGED") : IllegalStateException(reason)
    class Unavailable(cause: Throwable? = null) : IllegalStateException("NATIVE_CAPTURE_NOT_STABLE", cause)
    data class Result<State, Image, Peer>(val state: State, val image: Image, val peer: Peer)

    fun <Peer : Any> read(timeoutMillis: Long, projectBefore: (State) -> Peer): Result<State, Image, Peer> {
        return CaptureRead(now, wait).read(timeoutMillis) capture@ { remaining ->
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
                    return@capture Result(after, image, peer)
                }
                throw Changed()
            } finally {
                before?.let(releaseState)
                if (!accepted) {
                    after?.let(releaseState)
                    image?.let(releaseImage)
                }
            }
        }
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
