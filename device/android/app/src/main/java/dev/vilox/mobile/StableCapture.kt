package dev.vilox.mobile

import android.view.accessibility.AccessibilityEvent
import android.view.accessibility.AccessibilityNodeInfo

/** Events invalidate only the capture facts their SDK semantics can affect. */
internal class CaptureGeneration {
    data class Event(val generation: Long, val type: Int, val windowId: Int, val contentChanges: Int, val timeMs: Long)
    class Invalidated(val before: Long, val event: Event) : StableCapture.Changed("events=$before->${event.generation}") {
        val after: Long get() = event.generation
    }
    @Volatile private var latest = Event(0, 0, -1, 0, 0)
    data class Change(val event: Event, val source: AccessibilityNodeInfo?, val sourceFailure: Exception?)
    @Volatile private var activeRead: Read? = null

    /** One capture operation owns its event handles, including screenshot bookends. */
    inner class Read internal constructor() : java.io.Closeable {
        internal val events = mutableListOf<Change>()
        internal var overflow = false
        fun changes(after: Long, through: Long): List<Change> = synchronized(this@CaptureGeneration) {
            check(activeRead === this)
            if (overflow) throw StableCapture.Unavailable(IllegalStateException("capture event budget exceeded"))
            events.filter { it.event.generation > after && it.event.generation <= through }
        }
        @Suppress("DEPRECATION")
        override fun close() = synchronized(this@CaptureGeneration) {
            check(activeRead === this)
            activeRead = null
            val released = java.util.Collections.newSetFromMap(java.util.IdentityHashMap<AccessibilityNodeInfo, Boolean>())
            events.forEach { change -> change.source?.let { if (released.add(it)) it.recycle() } }
            events.clear()
        }
    }

    fun beginRead(): Read = synchronized(this) {
        check(activeRead == null)
        Read().also { activeRead = it }
    }
    fun currentRead(): Read = synchronized(this) { checkNotNull(activeRead) }

    // AOSP AccessibilityCache refreshes SELECTED at its source and clears the
    // SCROLLED source subtree. Neither event proves that captured facts stayed
    // equal: the consumer must independently remeasure that complete subtree,
    // just as for content changes (including zero and SUBTREE).
    fun scoped(event: Event): Boolean = scoped(event.type)
    private fun scoped(type: Int): Boolean = when (type) {
        AccessibilityEvent.TYPE_WINDOW_CONTENT_CHANGED,
        AccessibilityEvent.TYPE_VIEW_SCROLLED,
        AccessibilityEvent.TYPE_VIEW_SELECTED -> true
        else -> false
    }
    fun get(): Long = latest.generation
    fun latestEvent(): Event = latest
    fun record(eventType: Int, windowId: Int, contentChanges: Int, timeMs: Long,
               source: () -> AccessibilityNodeInfo? = { null }): Boolean {
        // Selection offsets are not published capture facts; input preflight
        // reads the live caret. Notifications/announcements convey information,
        // not a node mutation (notification sources are never available). Real
        // window/content changes still have their own events and measurements.
        if (eventType == AccessibilityEvent.TYPE_VIEW_TEXT_SELECTION_CHANGED ||
            eventType == AccessibilityEvent.TYPE_NOTIFICATION_STATE_CHANGED ||
            eventType == AccessibilityEvent.TYPE_ANNOUNCEMENT) return false
        val scoped = scoped(eventType)
        var node: AccessibilityNodeInfo? = null
        var failure: Exception? = null
        if (scoped && activeRead != null) {
            try { node = source() } catch (error: Exception) { failure = error }
        }
        synchronized(this) {
            // Publish one immutable record. A generation must never be paired
            // with another event's window/type while a read is being discarded.
            // The source IPC runs outside this monitor so it never blocks capture reads.
            latest = Event(latest.generation + 1, eventType, windowId, contentChanges, timeMs)
            val read = activeRead
            if (read == null) {
                recycle(node)
            } else {
                // Bound the same operation that owns the existing 10k-node
                // tree budget. Overflow cannot silently forget a mutation.
                if (read.events.size >= 10000) {
                    read.overflow = true
                    recycle(node)
                } else {
                    read.events.add(Change(latest, node, failure))
                }
            }
        }
        return true
    }
    @Suppress("DEPRECATION")
    private fun recycle(node: AccessibilityNodeInfo?) = node?.recycle()
}

/** The caller owns cancellation/deadlines; only invalidated reads are resampled. */
internal class CaptureRead(private val current: () -> Unit, private val wait: (Long) -> Unit) {
    fun <Value> read(sample: () -> Value): Value {
        while (true) {
            current()
            try {
                return sample()
            } catch (_: StableCapture.Changed) {
                // Invalidated reads have no native effect. Transport, cancellation
                // and SDK errors propagate; only the next sample is attempted.
            }
            current()
            wait(25)
        }
    }
}

/** Only reads are repeated. A changing capture never admits or repeats an input. */
internal class StableCapture<State : Any, Image : Any>(
    private val current: () -> Unit,
    private val wait: (Long) -> Unit,
    private val sample: () -> State,
    private val screenshot: () -> Image,
    private val same: (State, State) -> Boolean,
    private val releaseState: (State) -> Unit,
    private val releaseImage: (Image) -> Unit,
) {
    open class Changed(reason: String = "NATIVE_CAPTURE_CHANGED") : IllegalStateException(reason)
    class Unavailable(cause: Throwable? = null) : IllegalStateException("NATIVE_CAPTURE_UNAVAILABLE", cause)
    data class Result<State, Image, Peer>(val state: State, val image: Image, val peer: Peer)

    fun <Peer : Any> read(projectBefore: (State) -> Peer): Result<State, Image, Peer> {
        return CaptureRead(current, wait).read capture@ {
            var before: State? = null
            var after: State? = null
            var image: Image? = null
            var accepted = false
            try {
                before = sample()
                current()
                image = screenshot()
                current()
                after = sample()
                current()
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
) {
    // Diagnostic projection of data-class equality. It never replaces the
    // acceptance comparison or reads native nodes again.
    fun changedFields(other: CaptureFingerprint): List<String> = buildList {
        if (sessionId != other.sessionId) add("sessionId")
        if (app != other.app) add("app")
        if (activeWindowId != other.activeWindowId) add("activeWindowId")
        if (eventGeneration != other.eventGeneration) add("eventGeneration")
        if (windows != other.windows) add("windows")
        if (nodeValues != other.nodeValues) add("nodeValues")
        if (nodeIdentities != other.nodeIdentities) add("nodeIdentities")
    }
}
