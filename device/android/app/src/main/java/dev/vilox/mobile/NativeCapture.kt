package dev.vilox.mobile

import android.accessibilityservice.AccessibilityServiceInfo
import android.app.UiAutomation
import android.graphics.BitmapFactory
import android.graphics.Point
import android.graphics.Rect
import android.graphics.Region
import android.graphics.RegionIterator
import android.os.Build
import android.os.SystemClock
import android.util.Base64
import android.view.accessibility.AccessibilityEvent
import android.view.accessibility.AccessibilityNodeInfo
import android.view.accessibility.AccessibilityWindowInfo
import androidx.core.view.accessibility.AccessibilityNodeInfoCompat
import java.io.ByteArrayOutputStream
import java.lang.reflect.InvocationTargetException
import java.util.concurrent.atomic.AtomicLong
import org.json.JSONArray
import org.json.JSONObject

/** Empty/offscreen accessibility rectangles have no actionable screen area. */
internal object CaptureBounds {
    data class Region(val left: Int, val top: Int, val right: Int, val bottom: Int, val visible: Boolean)

    fun clip(left: Int, top: Int, right: Int, bottom: Int, width: Int, height: Int, nativeVisible: Boolean): Region {
        require(width > 0 && height > 0)
        val l = left.coerceIn(0, width)
        val t = top.coerceIn(0, height)
        // An inverted platform/provider rectangle is empty; sorting its edges
        // would manufacture a hit region that the native tree never reported.
        if (right < left || bottom < top) return Region(l, t, l, t, false)
        val r = right.coerceIn(0, width)
        val b = bottom.coerceIn(0, height)
        return Region(l, t, r, b, nativeVisible && r > l && b > t)
    }
}

internal class NativeCapture(private val ui: UiAutomation, private val session: ExecutionSession,
    private val displayRotation: (() -> Int)? = null, private val displaySize: () -> android.graphics.Point) {
    private val seq = AtomicLong()
    // The input sink waits for WindowManager transactions before a touch down.
    // Resolve its @TestApi barrier once, then revalidate the retained target
    // after that barrier at pointer admission. Accessibility frames alone can
    // retain a transition's transform while the outer rectangle is stationary.
    // Older systems do not expose the API 30 touch-region proof for pointers.
    private val syncInputTransactions = if (Build.VERSION.SDK_INT >= 30)
        UiAutomation::class.java.getMethod("syncInputTransactions") else null
    private val eventGeneration = CaptureGeneration()
    private val eventSignal = Object()
    init { ui.setOnAccessibilityEventListener { event ->
        if (eventGeneration.record(event.eventType, event.windowId, event.contentChangeTypes, event.eventTime) { event.source }) {
            synchronized(eventSignal) { eventSignal.notifyAll() }
        }
    } }
    private data class Frame(val app: String, val sessionId: String, val width: Int, val height: Int, val windowId: Int,
                             val windows: List<CaptureWindow>, val nodes: JSONArray,
                             val targets: Map<String, AccessibilityNodeInfo>, val png: ByteArray, val rotation: Int?)
    private data class Snapshot(val fingerprint: CaptureFingerprint, val nodes: JSONArray,
                                val targets: Map<String, AccessibilityNodeInfo>)
    private class CaptureTiming(val captureSeq: String, val projection: String) {
        var attempts = 0
        var cacheNs = 0L; var rootNs = 0L; var treeNs = 0L; var windowsNs = 0L
        var nodeCount = 0; var refreshCount = 0; var refreshNs = 0L
        var childCount = 0; var childNs = 0L; var childMaxNs = 0L; val childBins = LongArray(5)
        var screenshotCount = 0; var screenshotNs = 0L; var encodeCount = 0; var encodeNs = 0L
        var stage = "start"
    }
    internal inner class ActFrame internal constructor(
        val app: String, val width: Int, val height: Int, val windowId: Int,
        val windows: List<CaptureWindow>, val nodes: JSONArray,
        val targets: Map<String, AccessibilityNodeInfo>, val presentation: Long?, val generation: Long,
        val captureSeq: String, val invalidatedReads: Long, val rotation: Int?,
    ) : java.io.Closeable {
        // Frame windows and viewport are frozen. Live routing still goes
        // through requireUnchanged; path points share this captured union.
        private val touchGeometry by lazy(LazyThreadSafetyMode.NONE) { TouchGeometry(windowId, windows, width, height) }
        override fun close() = releaseTargets(targets)
        fun geometry() = touchGeometry
    }

    /** A completed native presentation timestamp is independent of AX cache equality. */
    private fun presented(windowId: Int): Long? {
        val stats = ui.getWindowContentFrameStats(windowId) ?: return null
        var latestCompleted = 0L
        for (index in 0 until stats.frameCount) {
            // The last slot can still be UNDEFINED while its frame is pending;
            // it does not erase completed presentations in this same sample.
            val presentedAt = stats.getFramePresentedTimeNano(index)
            if (presentedAt > latestCompleted) latestCompleted = presentedAt
        }
        return latestCompleted.takeIf { it > 0 }
    }

    fun actFrame(deadline: Long, pointer: Boolean, current: () -> Unit): ActFrame {
        current()
        val changes = eventGeneration.beginRead()
        val capture = seq.incrementAndGet().toString()
        var invalidatedReads = 0L
        var synchronizedSize: Point? = null
        var synchronizedRotation: Int? = null
        val started = SystemClock.elapsedRealtimeNanos()
        val timing = CaptureTiming(capture, "act")
        var completed = false
        fun invalidated(reason: String, change: CaptureGeneration.Invalidated? = null) {
            if (invalidatedReads++ == 0L || reason == "display-changed") android.util.Log.i("ViloxTiming",
                "stage=act.capture-invalidated sessionId=${session.id} captureSeq=$capture reason=$reason" +
                    (change?.let { " before=${it.before} after=${it.after}" } ?: ""))
        }
        try { while (true) {
            current()
            val size = displaySize()
            val rotation = displayRotation?.invoke()
            if (pointer && (synchronizedSize != size || synchronizedRotation != rotation)) {
                // A changed display invalidates the old surface barrier. AX
                // remeasurement alone does not: resetting its observer for
                // every discarded tree would manufacture more invalidations.
                syncInputSurface(capture, deadline, current)
                synchronizedSize = size
                synchronizedRotation = rotation
                if (size != displaySize() || rotation != displayRotation?.invoke()) { invalidated("display-changed"); continue }
            }
            val source = try { snapshot("act", deadline, current, timing = timing) }
            catch (change: StableCapture.Changed) {
                // Missing/replaced AX nodes and a remeasured window matrix are
                // the same discarded read as an event-generation change.
                // snapshot releases its unpublished handles before throwing.
                invalidated(if (change is CaptureGeneration.Invalidated) "ax-generation" else "capture-changed",
                    change as? CaptureGeneration.Invalidated)
                continue
            }
            var retained = false
            try {
                val presentation = if (pointer) presented(source.fingerprint.activeWindowId) else null
                current()
                if (size != displaySize() || rotation != displayRotation?.invoke()) { invalidated("display-changed"); continue }
                clipTree(source.nodes, size.x, size.y)
                return ActFrame(source.fingerprint.app, size.x, size.y, source.fingerprint.activeWindowId,
                    source.fingerprint.windows, source.nodes, source.targets, presentation,
                    source.fingerprint.eventGeneration, capture, invalidatedReads, rotation).also { retained = true; completed = true }
            } finally { if (!retained) releaseTargets(source.targets) }
        } } finally {
            changes.close()
            // Include discarded reads in the same sample's costs. Tree time
            // includes refresh time; these are nested durations, not additive.
            android.util.Log.i("ViloxTiming", JSONObject().put("event", "act_capture_timing")
                .put("sessionId", session.id).put("captureSeq", capture).put("pointer", pointer)
                .put("totalNs", SystemClock.elapsedRealtimeNanos() - started).put("completed", completed)
                .put("snapshotAttempts", timing.attempts).put("invalidatedReads", invalidatedReads)
                .put("cacheClearNs", timing.cacheNs).put("rootNs", timing.rootNs)
                .put("treeNs", timing.treeNs).put("windowsNs", timing.windowsNs)
                .put("visitedNodeCount", timing.nodeCount).put("nodeRefreshCount", timing.refreshCount)
                .put("nodeRefreshNs", timing.refreshNs)
                .put("childLookupCount", timing.childCount).put("childLookupNs", timing.childNs).put("childLookupMaxNs", timing.childMaxNs)
                .put("childLookupBins", childLookupBins(timing.childBins)).toString())
        }
    }

    fun validateActFrame(frame: ActFrame, pointer: Boolean, nativeTarget: Boolean, current: () -> Unit) {
        current()
        NativePreflight.require(displaySize() == Point(frame.width, frame.height), NativePreflight.Code.VIEWPORT_CHANGED)
        if (pointer) NativePreflight.require(frame.rotation != null && displayRotation?.invoke() == frame.rotation, NativePreflight.Code.VIEWPORT_CHANGED)
        ui.withActiveAccessibilityRoot { root ->
            NativePreflight.require(root?.windowId == frame.windowId && root.packageName?.toString() == frame.app,
                NativePreflight.Code.TARGET_WINDOW_CHANGED)
        }
        if (pointer) {
            frame.geometry().requireUnchanged(windows())
        }
        if (pointer && !nativeTarget) {
            val livePresentation = presented(frame.windowId)
            val presentationCurrent = frame.presentation != null && livePresentation != null &&
                livePresentation == frame.presentation
            if (!presentationCurrent) android.util.Log.i("ViloxTiming", JSONObject()
                .put("event", "act_presentation_guard").put("sessionId", session.id)
                .put("captureSeq", frame.captureSeq).put("windowId", frame.windowId)
                .put("nativeTarget", nativeTarget)
                .put("capturedPresentationNs", frame.presentation ?: JSONObject.NULL)
                .put("livePresentationNs", livePresentation ?: JSONObject.NULL).toString())
            NativePreflight.require(presentationCurrent, NativePreflight.Code.TARGET_STATE_CHANGED)
        }
        current()
    }

    fun waitActChange(generation: Long, deadline: Long, current: () -> Unit) {
        synchronized(eventSignal) {
            if (eventGeneration.get() == generation) {
                current()
                val remaining = deadline - SystemClock.uptimeMillis()
                if (remaining <= 0) return
                // Events accelerate the next condition read, but are not a
                // prerequisite: AX can omit a later content notification.
                // Return at the existing control checkpoint so the caller
                // remeasures readiness instead of retaining an old frame.
                eventSignal.wait(minOf(remaining, 50))
            }
        }
        current()
    }

    fun actScreenshot(current: () -> Unit): ActScreenshot = observe("pixels", current).let {
        ActScreenshot(it.getString("screenshot"), it.getString("captureSeq"), it.getString("appContext"))
    }
    private val frames = linkedMapOf<String, Frame>()
    private var frameBytes = 0L
    private fun bounds(node: AccessibilityNodeInfo) = Rect().also { node.getBoundsInScreen(it) }
    private class Budget(var nodes: Int = 0, var refreshCount: Int = 0, var refreshNs: Long = 0) {
        var childCount = 0; var childNs = 0L; var childMaxNs = 0L; val childBins = LongArray(5)
        fun childLookup(durationNs: Long) {
            childCount++; childNs += durationNs; childMaxNs = maxOf(childMaxNs, durationNs)
            val bucket = when {
                durationNs < 1_000_000 -> 0
                durationNs < 10_000_000 -> 1
                durationNs < 50_000_000 -> 2
                durationNs < 250_000_000 -> 3
                else -> 4
            }
            childBins[bucket]++
        }
    }

    private fun childLookupBins(bins: LongArray) = JSONObject().put("lt1ms", bins[0]).put("1to10ms", bins[1])
        .put("10to50ms", bins[2]).put("50to250ms", bins[3]).put("gte250ms", bins[4])

    private fun tree(node: AccessibilityNodeInfo?, width: Int, height: Int, capture: String,
                     path: String = "0", budget: Budget = Budget(), targets: MutableMap<String, AccessibilityNodeInfo>,
                     fresh: Boolean = false, clip: Boolean = true, deadline: Long? = null, current: () -> Unit = {},
                     descendants: Boolean = true, fields: Set<String>? = null): JSONArray {
        val result = JSONArray()
        if (node == null) { current(); return result }
        budget.nodes++
        targets["$capture:$path"] = node
        current()
        require(budget.nodes <= 10000 && path.count { it == '/' } < 64) { "capture tree exceeds budget" }
        if (fresh && deadline != null && SystemClock.uptimeMillis() >= deadline)
            throw StableCapture.Unavailable(IllegalStateException("tree read exhausted: nodes=${budget.nodes} depth=${path.count { it == '/' }}"))
        if (fresh && Build.VERSION.SDK_INT < 34) {
            val started = SystemClock.elapsedRealtimeNanos()
            try { if (!node.refresh()) throw StableCapture.Changed("node_refresh_failed") }
            finally { budget.refreshCount++; budget.refreshNs += SystemClock.elapsedRealtimeNanos() - started }
        }
        fun requested(field: String) = fields == null || field in fields || field == "text" || field == "enabled"
        val semantics = AccessibilityNodeInfoCompat.wrap(node)
        val showingHint = (requested("text") || requested("label")) && semantics.isShowingHintText
        val hint = if (requested("hint") || requested("placeholder")) semantics.hintText?.toString() else null
        val editable = node.isEditable
        val password = (requested("label") || requested("inputProtection")) && node.isPassword
        val text = if (requested("text") || requested("label")) node.text?.toString() else null
        val className = if (requested("class") || requested("role")) node.className?.toString() else null
        val packageName = if (requested("package")) node.packageName?.toString() else null
        val box = bounds(node)
        val clipped = if (clip) CaptureBounds.clip(box.left, box.top, box.right, box.bottom, width, height, node.isVisibleToUser)
            else CaptureBounds.Region(box.left, box.top, box.right, box.bottom, node.isVisibleToUser)
        val children = JSONArray()
        for (index in 0 until (if (descendants) node.childCount else 0)) {
            val childStarted = SystemClock.elapsedRealtimeNanos()
            // Measures the public lookup, including cache hits and SDK waiting;
            // it is not a claim that each lookup caused a remote transaction.
            val child = try { node.getChild(index) }
                finally { budget.childLookup(SystemClock.elapsedRealtimeNanos() - childStarted) }
            if (fresh && child == null) throw StableCapture.Changed("child_unavailable")
            val found = tree(child, width, height, capture, "$path/$index", budget, targets, fresh, clip, deadline, current,
                fields = fields)
            for (child in 0 until found.length()) children.put(found.get(child))
        }
        // UINode requires geometry, text and enabled even for projected reads.
        // Other fields follow the consumer projection and preserve missing facts.
        val value = JSONObject().put("nodeId", "$capture:$path")
            .put("bounds", JSONArray(listOf(clipped.left, clipped.top, clipped.right, clipped.bottom)))
            .put("visible", clipped.visible).put("children", children)
        if (requested("id")) value.put("id", node.viewIdResourceName ?: "")
        if (requested("text")) value.put("text", TextEdit.exposedValue(text, editable, showingHint))
        if (requested("class")) value.put("class", className ?: "")
        if (requested("package")) value.put("package", packageName ?: "")
        if (requested("enabled")) value.put("enabled", node.isEnabled)
        if (requested("clickable")) value.put("clickable", node.isClickable)
        if (requested("focused")) value.put("focused", node.isFocused)
        // A successful SDK read returning null means no accessible name/hint.
        // JSONObject.put(null) would omit this known fact, making every unnamed
        // container a possible match for a label selector. Unrequested fields
        // remain omitted; editable/password values still cannot become names.
        if (requested("label")) value.put("label", NativeSemantics.label(node.contentDescription?.toString(), text, editable, password, showingHint) ?: "")
        if (requested("placeholder")) value.put("placeholder", hint ?: "")
        if (requested("hint")) value.put("hint", hint ?: "")
        if (requested("scrollable")) value.put("scrollable", node.isScrollable)
        if (requested("selected")) value.put("selected", node.isSelected)
        if (requested("editable")) value.put("editable", editable)
        if (requested("inputProtection") && editable) value.put("inputProtection", if (password) "protected" else "public")
        if (requested("checked") && node.isCheckable) value.put("checked", node.isChecked)
        if (requested("role")) NativeSemantics.role(className ?: "", editable)?.let { value.put("role", it) }
        // These optional Go fields decode to scalar zero values. Mark their
        // omission explicitly so selector/property reads cannot invent facts.
        val unavailable = listOf("id", "class", "package", "clickable").filter { !requested(it) } +
            listOfNotNull(if (requested("class") && className == null) "class" else null,
                if (requested("package") && packageName == null) "package" else null)
        if (unavailable.isNotEmpty()) value.put("unavailableFields", JSONArray(unavailable))
        result.put(value)
        return result
    }

    @Suppress("DEPRECATION")
    private fun releaseTargets(targets: Map<String, AccessibilityNodeInfo>, borrowed: Collection<AccessibilityNodeInfo> = emptyList()) {
        val distinct = java.util.Collections.newSetFromMap(java.util.IdentityHashMap<AccessibilityNodeInfo, Boolean>())
        distinct.addAll(borrowed)
        targets.values.forEach { if (distinct.add(it)) it.recycle() }
    }

    // Every getChild result belongs to this read. Retained frame handles are
    // borrowed by identity; neither successful nor failed traversal may recycle them.
    internal fun temporaryTree(node: AccessibilityNodeInfo?, width: Int, height: Int, capture: String,
                               borrowed: Collection<AccessibilityNodeInfo> = emptyList(), descendants: Boolean = true): JSONArray {
        val targets = linkedMapOf<String, AccessibilityNodeInfo>()
        return try { tree(node, width, height, capture, targets = targets, descendants = descendants) }
        finally { releaseTargets(targets, borrowed) }
    }

    @Suppress("DEPRECATION")
    private fun windows(): List<CaptureWindow> {
        val nativeWindows = ui.windows
        try {
            require(nativeWindows.size <= 128) { "capture window budget exceeded" }
            return nativeWindows.map { window ->
                val box = Rect().also { window.getBoundsInScreen(it) }
                val parent = window.parent
                val parentId = try { parent?.id } finally { parent?.recycle() }
                val childIds = (0 until window.childCount).map {
                    val child = window.getChild(it) ?: throw StableCapture.Changed()
                    try { child.id } finally { child.recycle() }
                }
                val region = mutableListOf<TouchRect>()
                if (Build.VERSION.SDK_INT >= 30) {
                    val nativeRegion = Region().also { window.getRegionInScreen(it) }
                    val iterator = RegionIterator(nativeRegion)
                    val rectangle = Rect()
                    while (iterator.next(rectangle)) {
                        require(region.size < 1024) { "capture window region budget exceeded" }
                        region.add(TouchRect(rectangle.left, rectangle.top, rectangle.right, rectangle.bottom))
                    }
                } else if (!box.isEmpty) {
                    // A bounding rectangle safely over-blocks another window. It cannot
                    // prove that this window's own touch region has no holes.
                    region.add(TouchRect(box.left, box.top, box.right, box.bottom))
                }
                CaptureWindow(window.id, window.type, window.layer, parentId, childIds,
                    listOf(box.left, box.top, box.right, box.bottom), window.isActive, window.isFocused,
                    window.isAccessibilityFocused, window.title?.toString(),
                    if (Build.VERSION.SDK_INT >= 30) window.displayId else 0, region.toList(), Build.VERSION.SDK_INT >= 30)
            }.sortedWith(compareBy<CaptureWindow> { it.layer }.thenBy { it.id })
        } finally { nativeWindows.forEach { it.recycle() } }
    }

    private fun syncInputSurface(capture: String, deadline: Long, current: () -> Unit) {
        val started = SystemClock.elapsedRealtimeNanos()
        try {
            current()
            try { syncInputTransactions?.invoke(ui) }
            catch (error: InvocationTargetException) { throw error.targetException }
            // WMS synchronization does not refresh AccessibilityManager's
            // debounced window matrix. Recreate this UiAutomation service's
            // window observer before resolving any touch coordinates. Unlike
            // client cache clearing, this also discards the server-side matrix.
            // The UI lane is serialized; always restore the full service flags.
            val info = ui.serviceInfo
            val previousFlags = info.flags
            require(previousFlags and AccessibilityServiceInfo.FLAG_RETRIEVE_INTERACTIVE_WINDOWS != 0)
            try {
                info.flags = previousFlags and AccessibilityServiceInfo.FLAG_RETRIEVE_INTERACTIVE_WINDOWS.inv()
                ui.serviceInfo = info
            } finally {
                info.flags = previousFlags
                ui.serviceInfo = info
            }
            current()
            if (SystemClock.uptimeMillis() >= deadline) throw StableCapture.Unavailable()
        } finally {
            android.util.Log.i("ViloxTiming", "stage=input.surface-sync sessionId=${session.id} captureSeq=$capture duration_ns=${SystemClock.elapsedRealtimeNanos() - started}")
        }
    }

    private fun scopedChanges(read: CaptureGeneration.Read, after: Long, through: Long,
                              windowFactsReadAfterMs: Long? = null,
                              rootWindowId: Int? = null): List<CaptureGeneration.Change> {
        val changes = read.changes(after, through)
            // WINDOWS_CHANGED is covered by re-measuring the window table and root identity.
            .filterNot { coveredPriorChange(it.event, windowFactsReadAfterMs) || it.event.type == AccessibilityEvent.TYPE_WINDOWS_CHANGED }
            // The tree reads only the root window; changes in other windows are
            // discovered by re-measuring the window table before accepting.
            .filter { rootWindowId == null || it.event.windowId == rootWindowId }
        for (change in changes) {
            change.sourceFailure?.let { throw StableCapture.Unavailable(it) }
            if (!eventGeneration.scoped(change.event) || change.source == null || change.source.windowId != change.event.windowId)
                throw CaptureGeneration.Invalidated(after, change.event)
        }
        return changes
    }

    // The cache is cleared before these reads, so an event older than the read
    // start describes state that this capture has already observed.
    private fun coveredPriorChange(event: CaptureGeneration.Event, windowFactsReadAfterMs: Long?): Boolean =
        windowFactsReadAfterMs != null && event.timeMs > 0 && event.timeMs < windowFactsReadAfterMs

    private fun sourceRef(change: CaptureGeneration.Change, refs: Map<AccessibilityNodeInfo, List<String>>): String =
        refs[checkNotNull(change.source)]?.singleOrNull()
            ?: throw StableCapture.Changed("changed_source_missing_or_ambiguous")

    private data class SourceValidation(val generation: Long, val windows: List<CaptureWindow>)

    private fun windowFacts(windows: List<CaptureWindow>): JSONArray = JSONArray(windows.map { window ->
        JSONObject().put("id", window.id).put("type", window.type).put("layer", window.layer)
            .put("parentId", window.parentId ?: JSONObject.NULL).put("childIds", JSONArray(window.childIds))
            .put("bounds", JSONArray(window.bounds)).put("active", window.active).put("focused", window.focused)
            .put("accessibilityFocused", window.accessibilityFocused).put("title", window.title ?: JSONObject.NULL)
            .put("displayId", window.displayId).put("exactTouchRegion", window.exactTouchRegion)
            .put("touchRegion", JSONArray(window.touchRegion.map { JSONArray(it.toArray()) }))
    })

    /**
     * Sourced events identify ranges to measure, not a requirement for global AX
     * silence. Each affected subtree must reproduce the first complete sample's
     * fields, child order and native identities in an independent fresh read.
     * Notifications within an already measured range are covered by that pair
     * of actual measurements; a newly reported range joins the work list. This
     * establishes repeatable facts, not an atomic accessibility transaction.
     */
    @Suppress("DEPRECATION")
    private fun revalidateSources(read: CaptureGeneration.Read, generation: Long, capture: String, rootWindowId: Int, nodes: JSONArray,
                                  targets: Map<String, AccessibilityNodeInfo>, fields: Set<String>?, deadline: Long?,
                                  expectedWindows: List<CaptureWindow>, current: () -> Unit, scopes: JSONArray,
                                  windowFactsReadAfterMs: Long? = null): SourceValidation {
        val values = mutableMapOf<String, JSONObject>()
        fun index(nodes: JSONArray) {
            for (i in 0 until nodes.length()) {
                val node = nodes.getJSONObject(i)
                values[node.getString("nodeId")] = node
                index(node.getJSONArray("children"))
            }
        }
        index(nodes)
        // AccessibilityNodeInfo equality carries window/source-node identity;
        // resource IDs, labels, bounds and hashCode cannot identify a source.
        val refs = targets.entries.groupBy({ it.value }, { it.key })
        val covered = mutableSetOf<String>()
        val root = targets.getValue("$capture:0")
        val app = root.packageName?.toString()
        while (true) {
            current()
            val pending = scopedChanges(read, generation, eventGeneration.get(), windowFactsReadAfterMs, rootWindowId)
                .map { change -> sourceRef(change, refs) to change }.toMap()
                .filterKeys { it !in covered }
            // Prefer an ancestor once rather than refreshing its descendants
            // again. Path prefixes are valid only after native identity lookup.
            val ranges = pending.keys.filter { ref ->
                pending.keys.none { ancestor -> ref.startsWith("$ancestor/") }
            }
            for (ref in ranges) {
                current()
                val measuredFrom = eventGeneration.get()
                val started = SystemClock.elapsedRealtimeNanos()
                val temporary = linkedMapOf<String, AccessibilityNodeInfo>()
                val source = AccessibilityNodeInfo.obtain(checkNotNull(pending.getValue(ref).source))
                temporary[ref] = source
                try {
                    // Clear prefetched descendants as well as the source. On
                    // pre-34 SDKs tree() refreshes every node independently.
                    if (Build.VERSION.SDK_INT >= 34) ui.clearCache()
                    if (!source.refresh() || source != targets[ref]) throw StableCapture.Changed("changed_source_expired")
                    val measured = tree(source, 0, 0, capture, path = ref.removePrefix("$capture:"), targets = temporary,
                        fresh = true, clip = false, deadline = deadline, current = current, fields = fields).getJSONObject(0)
                    if (values.getValue(ref).toString() != measured.toString())
                        throw StableCapture.Changed("changed_source_subtree_facts:$ref")
                    val expected = targets.filterKeys { it == ref || it.startsWith("$ref/") }
                    if (expected != temporary) throw StableCapture.Changed("changed_source_subtree_identities:$ref")
                    covered.addAll(expected.keys)
                    scopes.put(JSONObject().put("ref", ref).put("windowId", source.windowId)
                        .put("package", source.packageName?.toString() ?: JSONObject.NULL)
                        .put("class", source.className?.toString() ?: JSONObject.NULL)
                        .put("id", source.viewIdResourceName ?: JSONObject.NULL).put("bounds", measured.getJSONArray("bounds"))
                        .put("eventType", pending.getValue(ref).event.type)
                        .put("contentChanges", pending.getValue(ref).event.contentChanges)
                        .put("nodeCount", temporary.size).put("generationBefore", measuredFrom)
                        .put("generationAfter", eventGeneration.get())
                        .put("durationNs", SystemClock.elapsedRealtimeNanos() - started))
                } finally { releaseTargets(temporary, targets.values) }
            }
            current()
            // Re-read the complete routing matrix and root identity; content
            // notifications cannot certify a window or active-root transition.
            val measuredWindows = windows()
            if (expectedWindows != measuredWindows) throw StableCapture.Changed("source_validation_windows_changed")
            val liveRoot = ui.rootInActiveWindow ?: throw StableCapture.Changed("source_validation_root_unavailable")
            try {
                if (liveRoot != root || liveRoot.windowId != root.windowId || liveRoot.packageName?.toString() != app)
                    throw StableCapture.Changed("source_validation_root_changed")
            } finally { releaseTargets(mapOf("root" to liveRoot), targets.values) }
            val through = eventGeneration.get()
            val finalChanges = scopedChanges(read, generation, through, windowFactsReadAfterMs, rootWindowId)
            // A notification in an unmeasured range must be measured too;
            // repeated notifications in a measured range do not restart it.
            if (finalChanges.all { sourceRef(it, refs) in covered }) return SourceValidation(through, measuredWindows)
        }
    }

    @Suppress("DEPRECATION")
    private fun snapshot(capture: String, deadline: Long?, current: () -> Unit,
                         fields: Set<String>? = null, timing: CaptureTiming? = null): Snapshot {
        current()
        timing?.let { it.attempts++ }
        val started = SystemClock.elapsedRealtimeNanos()
        val budget = Budget()
        val startedAtUptimeMs = SystemClock.uptimeMillis()
        var outcome = "failed"
        var invalidation: String? = null
        var rootWindow: Int? = null
        var invalidatingEvent: CaptureGeneration.Event? = null
        var observedWindows: List<CaptureWindow>? = null
        var validatedWindows: List<CaptureWindow>? = null
        var windowsMeasuredAtNs: Long? = null
        var revalidatedSources = 0
        var scopedEventCount = 0
        var windowFactsReadAfterMs: Long? = null
        var coveredWindowEventCount = 0
        val validatedScopes = JSONArray()
        var sourceValidationNs = 0L
        var cacheCleared = false
        val generation = eventGeneration.get()
        val changes = eventGeneration.currentRead()
        val sessionId = session.id
        // Stop unscoped events early. A sourced content/scroll/selection event
        // needs a completed tree and independent full-subtree measurement below.
        fun captureCurrent() {
            current()
            scopedChanges(changes, generation, eventGeneration.get(), windowFactsReadAfterMs, rootWindow)
        }
        try {
        // API 34+ clears this connection's AX cache before a new root/child
        // lookup can use its batched prefetch. Per-node refresh bypasses that
        // cache and disables prefetch, duplicating a native request per node.
        // Older APIs retain per-node refresh. Sourced content events, including
        // unknown contentChanges=0 and SUBTREE, must reproduce all affected
        // facts below. Input admission still refreshes the chosen target.
        timing?.stage = "cache"
        var stageStarted = SystemClock.elapsedRealtimeNanos()
        try { if (Build.VERSION.SDK_INT >= 34) cacheCleared = ui.clearCache() }
        finally { timing?.let { it.cacheNs += SystemClock.elapsedRealtimeNanos() - stageStarted } }
        stageStarted = SystemClock.elapsedRealtimeNanos()
        timing?.stage = "root"
        val root = try { ui.rootInActiveWindow }
            finally { timing?.let { it.rootNs += SystemClock.elapsedRealtimeNanos() - stageStarted } }
            ?: throw StableCapture.Changed("root_unavailable")
        rootWindow = root.windowId
        val targets = mutableMapOf("$capture:0" to root)
        var retained = false
        try {
            timing?.stage = "windows"
            stageStarted = SystemClock.elapsedRealtimeNanos()
            val windows = try {
                // AOSP commits WINDOWS_CHANGED's complete window table before
                // assigning its uptime timestamp, then delivers the callback
                // asynchronously. The successful clear above empties the window
                // cache; the intervening root lookup only populates node data,
                // and event callbacks can clear, but cannot populate, windows.
                // This lane's first full window query therefore reads the server
                // table. Only after it completes can strictly older notices be
                // covered. Equal and newer timestamps stay strict.
                windows().also {
                    if (cacheCleared) windowFactsReadAfterMs = startedAtUptimeMs
                }
            }
                finally { timing?.let { it.windowsNs += SystemClock.elapsedRealtimeNanos() - stageStarted } }
            observedWindows = windows
            windowsMeasuredAtNs = SystemClock.elapsedRealtimeNanos()
            if (windows.none { it.id == root.windowId }) throw StableCapture.Changed("root_window_unavailable")
            timing?.stage = "tree"
            stageStarted = SystemClock.elapsedRealtimeNanos()
            val nodes = try { tree(root, 0, 0, capture, budget = budget, targets = targets, fresh = true, clip = false,
                deadline = deadline, current = ::captureCurrent, fields = fields) }
            finally { timing?.let {
                it.treeNs += SystemClock.elapsedRealtimeNanos() - stageStarted
                it.nodeCount += budget.nodes; it.refreshCount += budget.refreshCount; it.refreshNs += budget.refreshNs
                it.childCount += budget.childCount; it.childNs += budget.childNs; it.childMaxNs = maxOf(it.childMaxNs, budget.childMaxNs)
                for (index in budget.childBins.indices) it.childBins[index] += budget.childBins[index]
            } }
            timing?.stage = "consistency"
            current()
            if (sessionId != session.id) throw StableCapture.Changed("session_changed")
            timing?.stage = "source-revalidation"
            stageStarted = SystemClock.elapsedRealtimeNanos()
            val validation = try {
                revalidateSources(changes, generation, capture, root.windowId, nodes, targets, fields, deadline,
                    windows, ::captureCurrent, validatedScopes, windowFactsReadAfterMs)
            } finally { sourceValidationNs += SystemClock.elapsedRealtimeNanos() - stageStarted }
            validatedWindows = validation.windows
            revalidatedSources = validatedScopes.length()
            val validatedChanges = changes.changes(generation, validation.generation)
            coveredWindowEventCount = validatedChanges.count { coveredPriorChange(it.event, windowFactsReadAfterMs) }
            scopedEventCount = validatedChanges.size - coveredWindowEventCount
            if (sessionId != session.id) throw StableCapture.Changed("session_changed")
            val fingerprint = CaptureFingerprint(sessionId, root.packageName?.toString() ?: "unknown", root.windowId,
                validation.generation, windows, nodes.toString(), targets.toMap())
            return Snapshot(fingerprint, nodes, targets.toMap()).also { retained = true; outcome = "completed" }
        } finally {
            if (!retained) releaseTargets(targets)
        }
        } catch (error: CaptureGeneration.Invalidated) {
            outcome = "invalidated"; invalidation = "event_generation_changed"; invalidatingEvent = error.event; throw error
        } catch (error: StableCapture.Changed) {
            outcome = "invalidated"; invalidation = error.message; throw error
        } catch (error: ReadAbandoned) { outcome = "abandoned"; throw error }
        catch (error: ExecutionSession.Stopped) { outcome = "session_stopping"; throw error }
        catch (error: NativeActAbort) { outcome = error.code; throw error }
        finally {
            val latest = eventGeneration.latestEvent()
            android.util.Log.i("ViloxTiming", JSONObject().put("event", "capture_snapshot")
                .put("sessionId", sessionId).put("captureSeq", timing?.captureSeq ?: capture)
                .put("projection", timing?.projection ?: JSONObject.NULL).put("attempt", timing?.attempts ?: JSONObject.NULL)
                .put("outcome", outcome).put("invalidation", invalidation ?: JSONObject.NULL)
                .put("lastStage", timing?.stage ?: JSONObject.NULL).put("totalNs", SystemClock.elapsedRealtimeNanos() - started)
                .put("generationBefore", generation).put("generationAfter", latest.generation).put("startedAtUptimeMs", startedAtUptimeMs)
                .put("scopedEventCount", scopedEventCount).put("revalidatedSourceCount", revalidatedSources).put("sourceRevalidationNs", sourceValidationNs)
                .put("windowFactsReadAfterUptimeMs", windowFactsReadAfterMs ?: JSONObject.NULL)
                .put("coveredPriorWindowEventCount", coveredWindowEventCount)
                .put("sourceValidationScopes", validatedScopes)
                .put("rootWindowId", rootWindow ?: JSONObject.NULL).put("visitedNodeCount", budget.nodes)
                .put("childLookupCount", budget.childCount).put("childLookupNs", budget.childNs).put("childLookupMaxNs", budget.childMaxNs)
                .put("childLookupBins", childLookupBins(budget.childBins))
                .put("invalidatingGeneration", invalidatingEvent?.generation ?: JSONObject.NULL)
                .put("invalidatingEventType", invalidatingEvent?.type ?: JSONObject.NULL)
                .put("invalidatingEventWindow", invalidatingEvent?.windowId ?: JSONObject.NULL)
                .put("invalidatingContentChanges", invalidatingEvent?.contentChanges ?: JSONObject.NULL)
                .put("invalidatingEventTimeMs", invalidatingEvent?.timeMs ?: JSONObject.NULL)
                // Both matrices are actual SDK queries. Equality includes the
                // complete routing, hierarchy and focus facts above.
                .put("windowsMeasuredAtNs", windowsMeasuredAtNs ?: JSONObject.NULL)
                .put("observedWindows", observedWindows?.let(::windowFacts) ?: JSONObject.NULL)
                .put("validatedWindows", validatedWindows?.let(::windowFacts) ?: JSONObject.NULL)
                .put("rootIdentityRevalidated", validatedWindows != null)
                // Latest hints may be newer than the event captured at invalidation.
                .put("latestEventType", latest.type).put("latestEventWindow", latest.windowId)
                .put("latestContentChanges", latest.contentChanges).put("latestEventTimeMs", latest.timeMs).toString())
        }
    }

    private fun readSnapshot(capture: String, size: Point, current: () -> Unit, fields: Set<String>? = null,
                             timing: CaptureTiming): Snapshot = CaptureRead(
        current,
        { milliseconds -> current(); Thread.sleep(milliseconds); current() },
    ).read {
        // The connection/session owner bounds this whole read. A private tree
        // deadline would discard a valid slow traversal before its owner ends it.
        val source = snapshot(capture, null, current, fields = fields, timing = timing)
        var accepted = false
        try {
            current()
            if (size != displaySize() || source.fingerprint.sessionId != session.id) throw StableCapture.Changed()
            source.also { accepted = true }
        } finally { if (!accepted) releaseTargets(source.targets) }
    }

    private inline fun <Value> timedRead(projection: String, current: () -> Unit,
                                         read: (String, CaptureTiming) -> Value): Value {
        val capture = seq.incrementAndGet().toString()
        val started = SystemClock.elapsedRealtimeNanos()
        val timing = CaptureTiming(capture, projection)
        val changes = eventGeneration.beginRead()
        var outcome = "failed"
        try { current(); return read(capture, timing).also { outcome = "completed" } }
        catch (error: ReadAbandoned) { outcome = "abandoned"; throw error }
        catch (error: ExecutionSession.Stopped) { outcome = "session_stopping"; throw error }
        catch (error: NativeActAbort) { outcome = error.code; throw error }
        catch (error: StableCapture.Changed) { outcome = "capture_changed"; throw error }
        catch (error: StableCapture.Unavailable) { outcome = "capture_unavailable"; throw error }
        finally {
            changes.close()
            // Includes every discarded attempt. Refresh is nested in treeNs;
            // screenshot and PNG encoding are separate from tree collection.
            android.util.Log.i("ViloxTiming", JSONObject().put("event", "read_capture_timing")
                .put("sessionId", session.id).put("captureSeq", capture).put("projection", projection)
                .put("outcome", outcome).put("lastStage", timing.stage)
                .put("totalNs", SystemClock.elapsedRealtimeNanos() - started)
                .put("snapshotAttempts", timing.attempts).put("cacheClearNs", timing.cacheNs).put("rootNs", timing.rootNs)
                .put("treeNs", timing.treeNs).put("windowsNs", timing.windowsNs)
                .put("visitedNodeCount", timing.nodeCount).put("nodeRefreshCount", timing.refreshCount).put("nodeRefreshNs", timing.refreshNs)
                .put("childLookupCount", timing.childCount).put("childLookupNs", timing.childNs).put("childLookupMaxNs", timing.childMaxNs)
                .put("childLookupBins", childLookupBins(timing.childBins))
                .put("screenshotCount", timing.screenshotCount).put("screenshotNs", timing.screenshotNs)
                .put("encodeCount", timing.encodeCount).put("encodeNs", timing.encodeNs).toString())
        }
    }

    private fun clipTree(nodes: JSONArray, width: Int, height: Int) {
        for (index in 0 until nodes.length()) {
            val node = nodes.getJSONObject(index)
            val box = node.getJSONArray("bounds")
            val clipped = CaptureBounds.clip(box.getInt(0), box.getInt(1), box.getInt(2), box.getInt(3), width, height, node.getBoolean("visible"))
            node.put("bounds", JSONArray(listOf(clipped.left, clipped.top, clipped.right, clipped.bottom)))
                .put("visible", clipped.visible)
            clipTree(node.getJSONArray("children"), width, height)
        }
    }

    // Readiness does not retain native targets or pixels. Only observe() can
    // publish an input frame; the final input guard still checks that frame.
    fun candidate(current: () -> Unit, fields: Set<String>? = null): JSONObject = timedRead("candidate", current) { capture, timing ->
        val size = displaySize()
        require(size.x > 0 && size.y > 0) { "display geometry unavailable" }
        val source = readSnapshot(capture, size, current, fields, timing)
        try {
            current()
            val nodes = source.nodes
            clipTree(nodes, size.x, size.y)
            timing.stage = "projection"
            return@timedRead JSONObject().put("treeStructure", "hierarchical").put("treeComplete", true).put("tree", nodes)
                .put("appContext", source.fingerprint.app).put("captureSeq", capture)
                .put("sessionId", source.fingerprint.sessionId)
                .put("viewport", JSONObject().put("physicalSize", JSONArray(listOf(size.x, size.y)))
                    .put("logicalSize", JSONArray(listOf(size.x, size.y)))
                    .put("orientation", if (size.x > size.y) "landscape" else "portrait")
                    .put("transform", JSONArray(listOf(1, 0, 0, 1, 0, 0))))
                .apply { if ((fields == null || "keyboardVisible" in fields) && source.fingerprint.windows.isNotEmpty())
                    put("keyboardVisible", source.fingerprint.windows.any { it.type == AccessibilityWindowInfo.TYPE_INPUT_METHOD }) }
        } finally { releaseTargets(source.targets) }
    }

    private fun publish(capture: String, projection: String, frame: Frame, peer: JSONArray? = null): JSONObject {
        check(frame.sessionId == session.id) { "execution session changed during capture" }
        val proof = JSONObject().put("method", when (projection) {
            "tree" -> "tree-only-v1"
            "pixels" -> "pixels-only-v1"
            else -> "android-ax-bookends-v1"
        }).put("source", JSONObject().put("sessionId", frame.sessionId))
        if (peer != null) proof.put("peerTree", peer)
        val result = JSONObject().put("projection", projection).put("capture", proof)
            .put("appContext", frame.app).put("captureSeq", capture).put("sessionId", frame.sessionId)
            .put("viewport", JSONObject().put("physicalSize", JSONArray(listOf(frame.width, frame.height)))
                .put("logicalSize", JSONArray(listOf(frame.width, frame.height)))
                .put("orientation", if (frame.width > frame.height) "landscape" else "portrait")
                .put("transform", JSONArray(listOf(1, 0, 0, 1, 0, 0))))
        if (projection != "pixels") result.put("treeStructure", "hierarchical").put("treeComplete", true)
            .put("tree", frame.nodes).put("keyboardVisible", frame.windows.any { it.type == AccessibilityWindowInfo.TYPE_INPUT_METHOD })
        if (projection != "tree") result.put("screenshot", Base64.encodeToString(frame.png, Base64.NO_WRAP))
        synchronized(frames) {
            frames[capture] = frame
            frameBytes += frame.png.size
            while (frames.size > 16 || frameBytes > 64L * 1024 * 1024) frames.remove(frames.keys.first())?.let {
                frameBytes -= it.png.size
                releaseTargets(it.targets, frames.values.flatMap { kept -> kept.targets.values })
            }
        }
        return result
    }

    private fun png(image: android.graphics.Bitmap): ByteArray {
        val output = ByteArrayOutputStream()
        check(image.compress(android.graphics.Bitmap.CompressFormat.PNG, 100, output))
        return output.toByteArray().also { require(it.size <= 32 * 1024 * 1024) { "capture screenshot exceeds budget" } }
    }

    private fun compareBookends(capture: String, before: Snapshot, after: Snapshot, current: () -> Unit): Boolean {
        current()
        val first = before.fingerprint
        val last = after.fingerprint
        var matched = first.copy(eventGeneration = last.eventGeneration) == last
        var localGenerationValidated = false
        if (matched && first.eventGeneration != last.eventGeneration) {
            val changes = scopedChanges(eventGeneration.currentRead(), first.eventGeneration, last.eventGeneration,
                rootWindowId = first.activeWindowId)
            // Explicit published text/label changes across the screenshot still
            // invalidate it even if the value later returns. Other content
            // notifications require the two complete, equal tree measurements
            // above, with every source mapped to that measured native identity.
            val published = AccessibilityEvent.CONTENT_CHANGE_TYPE_TEXT or AccessibilityEvent.CONTENT_CHANGE_TYPE_CONTENT_DESCRIPTION
            // Tree-only source remeasurement does not prove that scrolling or
            // selection left the screenshot unchanged between equal endpoints.
            // Preserve the original content-only bookend acceptance boundary.
            matched = changes.none { it.event.type != AccessibilityEvent.TYPE_WINDOW_CONTENT_CHANGED ||
                it.event.contentChanges and published != 0 }
            if (matched) {
                val refs = after.targets.entries.groupBy({ it.value }, { it.key })
                changes.forEach { sourceRef(it, refs) }
                localGenerationValidated = true
            }
        }
        val changed = first.changedFields(last)
        val commonRefs = first.nodeIdentities.keys.intersect(last.nodeIdentities.keys)
        val changedIdentities = commonRefs.filter { first.nodeIdentities[it] != last.nodeIdentities[it] }
        val output = JSONObject().put("event", "capture_bookends").put("sessionId", session.id).put("captureSeq", capture)
            .put("matched", matched).put("changedFields", JSONArray(changed))
            .put("localGenerationValidated", localGenerationValidated)
            .put("generationBefore", first.eventGeneration).put("generationAfter", last.eventGeneration)
            .put("windowCountBefore", first.windows.size).put("windowCountAfter", last.windows.size)
            .put("nodeCountBefore", first.nodeIdentities.size).put("nodeCountAfter", last.nodeIdentities.size)
            .put("addedNodeRefCount", last.nodeIdentities.keys.count { it !in first.nodeIdentities })
            .put("removedNodeRefCount", first.nodeIdentities.keys.count { it !in last.nodeIdentities })
            .put("changedNativeIdentityCount", changedIdentities.size)
            .put("firstChangedNativeIdentityRef", changedIdentities.firstOrNull() ?: JSONObject.NULL)
        if ("nodeValues" in changed) {
            fun flatten(nodes: JSONArray, result: MutableMap<String, JSONObject>) {
                for (index in 0 until nodes.length()) {
                    val node = nodes.getJSONObject(index)
                    result[node.getString("nodeId")] = node
                    flatten(node.getJSONArray("children"), result)
                }
            }
            val oldNodes = linkedMapOf<String, JSONObject>().also { flatten(before.nodes, it) }
            val newNodes = linkedMapOf<String, JSONObject>().also { flatten(after.nodes, it) }
            val changedValueFields = linkedSetOf<String>()
            var changedNodeCount = 0
            for (ref in commonRefs) {
                val old = oldNodes.getValue(ref)
                val fresh = newNodes.getValue(ref)
                val fields = (old.keys().asSequence().toSet() + fresh.keys().asSequence().toSet()) - "children"
                val changedFields = fields.filter { old.opt(it)?.toString() != fresh.opt(it)?.toString() }
                if (changedFields.isNotEmpty()) { changedNodeCount++; changedValueFields.addAll(changedFields) }
            }
            output.put("changedNodeValueCount", changedNodeCount).put("changedNodeValueFields", JSONArray(changedValueFields.toList()))
        }
        android.util.Log.i("ViloxTiming", output.toString())
        return matched
    }

    private fun readScreenshot(current: () -> Unit, timing: CaptureTiming): android.graphics.Bitmap {
        current()
        timing.stage = "screenshot"
        val started = SystemClock.elapsedRealtimeNanos()
        timing.screenshotCount++
        return try { ui.takeScreenshot() ?: error("screenshot unavailable") }
        finally { timing.screenshotNs += SystemClock.elapsedRealtimeNanos() - started }
    }

    private fun encodeScreenshot(image: android.graphics.Bitmap, current: () -> Unit, timing: CaptureTiming): ByteArray {
        current()
        timing.stage = "png"
        val started = SystemClock.elapsedRealtimeNanos()
        timing.encodeCount++
        val encoded = try { png(image) } finally { timing.encodeNs += SystemClock.elapsedRealtimeNanos() - started }
        current()
        return encoded
    }

    fun observe(projection: String, current: () -> Unit): JSONObject = timedRead(projection, current) { capture, timing ->
        val size = displaySize()
        val rotation = displayRotation?.invoke()
        require(size.x > 0 && size.y > 0) { "display geometry unavailable" }
        if (projection == "tree") {
            val source = readSnapshot(capture, size, current, timing = timing)
            var retained = false
            try {
                current()
                if (size != displaySize() || rotation != displayRotation?.invoke()) throw StableCapture.Changed()
                clipTree(source.nodes, size.x, size.y)
                timing.stage = "publish"
                return@timedRead publish(capture, projection, Frame(source.fingerprint.app, source.fingerprint.sessionId, size.x, size.y,
                    source.fingerprint.activeWindowId, source.fingerprint.windows, source.nodes, source.targets, byteArrayOf(), rotation)).also { retained = true }
            } finally { if (!retained) releaseTargets(source.targets) }
        }
        if (projection == "pixels") {
            val sessionId = session.id
            timing.stage = "root"
            var rootStarted = SystemClock.elapsedRealtimeNanos()
            val identity = try { ui.withActiveAccessibilityRoot { root ->
                requireNotNull(root) { "active App unavailable" }
                root.packageName.toString() to root.windowId
            } } finally { timing.rootNs += SystemClock.elapsedRealtimeNanos() - rootStarted }
            timing.stage = "windows"
            val windowsStarted = SystemClock.elapsedRealtimeNanos()
            val windows = try { windows() } finally { timing.windowsNs += SystemClock.elapsedRealtimeNanos() - windowsStarted }
            val image = readScreenshot(current, timing)
            try {
                current()
                timing.stage = "root"
                rootStarted = SystemClock.elapsedRealtimeNanos()
                val after = try { ui.withActiveAccessibilityRoot { root -> root?.packageName?.toString() to root?.windowId } }
                    finally { timing.rootNs += SystemClock.elapsedRealtimeNanos() - rootStarted }
                timing.stage = "consistency"
                if (identity != after || image.width != size.x || image.height != size.y || size != displaySize() || rotation != displayRotation?.invoke()) throw StableCapture.Changed()
                val encoded = encodeScreenshot(image, current, timing)
                timing.stage = "publish"
                return@timedRead publish(capture, projection, Frame(identity.first, sessionId, size.x, size.y, identity.second,
                    windows, JSONArray(), emptyMap(), encoded, rotation))
            } finally { image.recycle() }
        }
        require(projection == "combined") { "unknown observation projection" }
        val stable = StableCapture(
            current = current,
            wait = { milliseconds -> current(); Thread.sleep(milliseconds); current() },
            sample = { snapshot(capture, null, current, timing = timing) },
            screenshot = { readScreenshot(current, timing) },
            same = { before, after -> compareBookends(capture, before, after, current) },
            releaseState = { releaseTargets(it.targets) },
            releaseImage = { it.recycle() },
        ).read { it.fingerprint.nodeValues }
        val source = stable.state
        val image = stable.image
        var retained = false
        try {
            current()
            if (size != displaySize() || rotation != displayRotation?.invoke() || image.width != size.x || image.height != size.y) throw StableCapture.Changed()
            val peer = JSONArray(stable.peer)
            clipTree(source.nodes, image.width, image.height)
            clipTree(peer, image.width, image.height)
            val encoded = encodeScreenshot(image, current, timing)
            timing.stage = "publish"
            return@timedRead publish(capture, projection, Frame(source.fingerprint.app, source.fingerprint.sessionId, image.width, image.height,
                source.fingerprint.activeWindowId, source.fingerprint.windows, source.nodes, source.targets, encoded, rotation), peer).also { retained = true }
        } finally {
            image.recycle()
            if (!retained) releaseTargets(source.targets)
        }
    }

    fun close() {
        ui.setOnAccessibilityEventListener(null)
        synchronized(frames) {
            releaseTargets(frames.values.flatMap { it.targets.entries }.associate { it.key to it.value })
            frames.clear()
            frameBytes = 0
        }
    }

    private fun frame(command: JSONObject): Frame = NativePreflight.stage(NativePreflight.Code.CAPTURE_FRAME_INVALID) {
        val given = command.optJSONObject("observation") ?: error("observation required")
        val source = synchronized(frames) { frames[given.getString("captureSeq")] } ?: error("capture expired")
        require(given.getString("sessionId") == session.id && source.sessionId == session.id)
        require(given.getString("appContext") == source.app)
        val size = given.getJSONObject("viewport").getJSONArray("physicalSize")
        require(size.length() == 2 && size.getInt(0) == source.width && size.getInt(1) == source.height)
        source
    }

    fun validate(command: JSONObject, allowed: List<String>, current: () -> Unit) {
        val params = command.getJSONObject("params")
        val app = params.getString("app")
        NativePreflight.require(app in allowed, NativePreflight.Code.APP_OUT_OF_SCOPE)
        val operation = command.getString("operation")
        if (params.has("visualGuard")) visualGuard(params, operation, null)
        if (operation in listOf("launch", "terminate")) return
        val source = frame(command)
        val pointer = operation in listOf("tap", "longPress", "doubleTap", "swipe", "gesture", "drag", "pinch")
        if (pointer) {
            // Reads may describe a moving surface. Before any pointer event,
            // synchronize the same surface as the SDK input sink, then discard
            // AX's cached transform. Subsequent live target checks reject stale
            // coordinates before effects; only the Engine may resolve again.
            syncInputSurface(command.getJSONObject("observation").getString("captureSeq"), SystemClock.uptimeMillis() + 3000, current)
            if (Build.VERSION.SDK_INT >= 34) ui.clearCache()
        }
        ui.withActiveAccessibilityRoot { current ->
            NativePreflight.require(current?.packageName?.toString() == app && source.app == app, NativePreflight.Code.APP_CONTEXT_CHANGED)
        }
        NativePreflight.require(source.sessionId == session.id && command.getString("sessionId") == source.sessionId, NativePreflight.Code.SESSION_CHANGED)
        // Text and keys do not inject a screen point. App/session ownership
        // still applies, but display dimensions cannot make them actionable.
        if (operation == "type" || operation == "key") return
        val size = NativePreflight.stage(NativePreflight.Code.VIEWPORT_CHANGED) { displaySize() }
        NativePreflight.require(source.width == size.x && source.height == size.y, NativePreflight.Code.VIEWPORT_CHANGED)
        if (pointer) NativePreflight.require(source.rotation != null && displayRotation?.invoke() == source.rotation, NativePreflight.Code.VIEWPORT_CHANGED)
        val touch = if (pointer) touchGeometry(source) else null
        fun validPoint(x: Double, y: Double) = x.isFinite() && y.isFinite() && x >= 0 && y >= 0 && x < source.width && y < source.height &&
            touch?.contains(x, y) == true && touch.contains(x.toFloat().toDouble(), y.toFloat().toDouble())
        if (params.has("x") || params.has("y")) require(validPoint(params.getDouble("x"), params.getDouble("y"))) { "coordinates outside capture" }
        if (operation in listOf("gesture", "swipe", "drag")) {
            for (key in listOf("from", "to")) {
                val point = params.getJSONArray(key)
                NativePreflight.require(point.length() == 2 && validPoint(point.getDouble(0), point.getDouble(1)),
                    if (key == "from") NativePreflight.Code.GESTURE_START_COVERED else NativePreflight.Code.GESTURE_END_COVERED)
            }
            val from = params.getJSONArray("from")
            val to = params.getJSONArray("to")
            touch!!.requirePath(from.getDouble(0).toFloat() to from.getDouble(1).toFloat(),
                to.getDouble(0).toFloat() to to.getDouble(1).toFloat())
        }
        if (operation == "pinch") {
            if (params.has("selector")) { bounds(params, command); return }
            val center = params.getJSONArray("center")
            require(center.length() == 2 && validPoint(center.getDouble(0), center.getDouble(1)))
        }
    }

    fun pointerGeometry(command: JSONObject): InputDisplayGeometry = frame(command).let { source ->
        InputDisplayGeometry(requireNotNull(source.rotation), source.width, source.height)
    }

    fun pointerEvidence(command: JSONObject): JSONObject {
        val source = frame(command)
        val selector = command.getJSONObject("params").optJSONObject("selector")
        val selected = selector?.let { select(source.nodes, it).single() }
        val ref = selected?.getString("nodeId")
        return JSONObject().put("captureSeq", command.getJSONObject("observation").getString("captureSeq"))
            .put("windowId", source.windowId).put("targetRef", ref ?: JSONObject.NULL)
            .put("retainedTargetHandleHash", ref?.let { source.targets[it]?.hashCode() } ?: JSONObject.NULL)
            .put("targetBounds", selected?.optJSONArray("bounds") ?: JSONObject.NULL)
    }

    private fun visualGuard(params: JSONObject, operation: String, source: Frame?): VisualGuard? =
        NativePreflight.stage(NativePreflight.Code.VISUAL_GUARD_INVALID) {
            if (!params.has("visualGuard")) return@stage null
            require(operation in listOf("tap", "longPress", "doubleTap") && !params.has("selector") && params.has("x") && params.has("y"))
            val guard = params.getJSONObject("visualGuard")
            require(guard.length() == 1 && guard.has("bounds"))
            val bounds = guard.getJSONArray("bounds")
            require(bounds.length() == 4 && (0 until 4).all { bounds.get(it) is Number })
            if (source == null) return@stage null
            VisualGuard.region((0 until 4).map { bounds.get(it) as Number }, source.width, source.height,
                params.getDouble("x"), params.getDouble("y"))
        }

    private fun validateVisualPixels(source: Frame, guard: VisualGuard) {
        NativePreflight.stage(NativePreflight.Code.VISUAL_GUARD_INVALID) {
            val captured = BitmapFactory.decodeByteArray(source.png, 0, source.png.size) ?: error("capture pixels unavailable")
            try {
                val live = ui.takeScreenshot() ?: error("live pixels unavailable")
                try {
                    require(!captured.isRecycled && !live.isRecycled && captured.width == source.width && captured.height == source.height && live.width == source.width && live.height == source.height)
                    val same = guard.unchanged({ y, row -> captured.getPixels(row, 0, row.size, guard.left, y, row.size, 1) },
                        { y, row -> live.getPixels(row, 0, row.size, guard.left, y, row.size, 1) })
                    NativePreflight.require(same, NativePreflight.Code.VISUAL_GUARD_CHANGED)
                } finally { live.recycle() }
            } finally { captured.recycle() }
        }
    }

    private fun select(nodes: JSONArray, selector: JSONObject): List<JSONObject> {
        val found = mutableListOf<JSONObject>()
        for (index in 0 until nodes.length()) {
            val node = nodes.getJSONObject(index)
            val match = selector.length() == 1 && selector.has("nodeId") && node.getString("nodeId") == selector.getString("nodeId")
            if (match) found.add(node)
            found.addAll(select(node.getJSONArray("children"), selector))
        }
        return found
    }
    private fun targetFields(command: JSONObject): Set<String>? {
        val guard = command.getJSONObject("targetGuard")
        return when (guard.getString("kind")) {
            "snapshot" -> null
            "selector" -> guard.getJSONArray("fields").let { fields -> (0 until fields.length()).map { fields.getString(it) }.toSet() }
            else -> throw IllegalArgumentException("target guard kind required")
        }
    }
    private fun unknown(node: JSONObject, fields: Set<String>?): Boolean {
        val unavailable = node.optJSONArray("unavailableFields") ?: return false
        return (0 until unavailable.length()).any { fields == null || unavailable.getString(it) in fields }
    }
    private fun mismatch(live: JSONObject, source: JSONObject, fields: Set<String>?): NativePreflight.Code? {
        val required = fields?.plus(setOf("id", "class", "package", "bounds", "inputProtection", "enabled", "clickable", "visible", "editable"))
        if (unknown(live, required) || unknown(source, required)) return NativePreflight.Code.TARGET_STATE_CHANGED
        return NativePreflight.mismatch({ source.opt(it)?.toString() }, { live.opt(it)?.toString() }, fields)
    }
    private fun requireSameNode(live: JSONObject, source: JSONObject, fields: Set<String>?) {
        mismatch(live, source, fields)?.let { throw NativePreflight.Rejected(it) }
    }
    private fun matching(nodes: JSONArray, source: JSONObject, fields: Set<String>?): List<JSONObject> {
        val out = mutableListOf<JSONObject>()
        for (index in 0 until nodes.length()) {
            val node = nodes.getJSONObject(index)
            if (mismatch(node, source, fields) == null) out.add(node)
            out.addAll(matching(node.getJSONArray("children"), source, fields))
        }
        return out
    }
    private fun touchGeometry(source: Frame): TouchGeometry {
        ui.withActiveAccessibilityRoot { current ->
            NativePreflight.require(current?.windowId == source.windowId && current?.packageName?.toString() == source.app, NativePreflight.Code.TARGET_WINDOW_CHANGED)
        }
        return TouchGeometry(source.windowId, source.windows, source.width, source.height).also { it.requireUnchanged(windows()) }
    }
    fun point(params: JSONObject, command: JSONObject): Pair<Float, Float> {
        val source = frame(command)
        val geometry = touchGeometry(source)
        if (params.has("x") && params.has("y")) {
            val x = params.getDouble("x"); val y = params.getDouble("y")
            geometry.at(x, y)
            visualGuard(params, command.getString("operation"), source)?.let { validateVisualPixels(source, it) }
            geometry.requireUnchanged(windows())
            return x.toFloat() to y.toFloat()
        }
        val selected = select(source.nodes, params.getJSONObject("selector"))
        NativePreflight.require(selected.size == 1, NativePreflight.Code.SELECTOR_NOT_UNIQUE)
        NativePreflight.require(selected[0].getBoolean("enabled"), NativePreflight.Code.TARGET_NOT_ENABLED)
        NativePreflight.require(selected[0].getBoolean("visible"), NativePreflight.Code.TARGET_NOT_VISIBLE)
        val live = temporaryTree(ui.rootInActiveWindow, source.width, source.height, "live", source.targets.values)
        val fields = targetFields(command)
        NativePreflight.require(matching(live, selected[0], fields).size == 1, NativePreflight.Code.TARGET_STATE_CHANGED)
        val target = source.targets[selected[0].getString("nodeId")] ?: throw NativePreflight.Rejected(NativePreflight.Code.TARGET_HANDLE_MISSING)
        NativePreflight.require(target.refresh(), NativePreflight.Code.TARGET_HANDLE_EXPIRED)
        requireSameNode(temporaryTree(target, source.width, source.height, "target", source.targets.values).getJSONObject(0), selected[0], fields)
        val box = selected[0].getJSONArray("bounds")
        require(box.getInt(2) > box.getInt(0) && box.getInt(3) > box.getInt(1)) { "selected element outside viewport" }
        geometry.requireUnchanged(windows())
        return geometry.point(TouchRect(box.getInt(0), box.getInt(1), box.getInt(2), box.getInt(3)))
    }

    fun bounds(params: JSONObject, command: JSONObject): IntArray {
        point(params, command)
        val node = select(frame(command).nodes, params.getJSONObject("selector")).single()
        val box = node.getJSONArray("bounds")
        val center = params.optJSONArray("center")?.let { it.getDouble(0) to it.getDouble(1) }
        return touchGeometry(frame(command)).target(TouchRect(box.getInt(0), box.getInt(1), box.getInt(2), box.getInt(3)), center).toArray()
    }

    fun pinchBounds(params: JSONObject, command: JSONObject): IntArray {
        if (params.has("selector")) return bounds(params, command)
        val center = params.getJSONArray("center")
        return touchGeometry(frame(command)).at(center.getDouble(0), center.getDouble(1)).toArray()
    }

    /** Return the exact live editable node proven against this capture, never a selector alias. */
    fun editableTarget(params: JSONObject, command: JSONObject): AccessibilityNodeInfo {
        val source = frame(command)
        val selected = select(source.nodes, params.getJSONObject("selector"))
        NativePreflight.require(selected.size == 1, NativePreflight.Code.SELECTOR_NOT_UNIQUE)
        NativePreflight.require(selected[0].getBoolean("enabled"), NativePreflight.Code.TARGET_NOT_ENABLED)
        NativePreflight.require(selected[0].getBoolean("visible"), NativePreflight.Code.TARGET_NOT_VISIBLE)
        ui.withActiveAccessibilityRoot { root ->
            NativePreflight.require(root?.packageName?.toString() == source.app, NativePreflight.Code.TARGET_APP_CHANGED)
        }
        val node = source.targets[selected[0].getString("nodeId")] ?: throw NativePreflight.Rejected(NativePreflight.Code.TARGET_HANDLE_MISSING)
        NativePreflight.require(node.refresh(), NativePreflight.Code.TARGET_HANDLE_EXPIRED)
        NativePreflight.require(node.isEditable, NativePreflight.Code.TARGET_NOT_EDITABLE)
        NativePreflight.require(node.isVisibleToUser, NativePreflight.Code.TARGET_NOT_VISIBLE)
        NativePreflight.require(node.isEnabled, NativePreflight.Code.TARGET_NOT_ENABLED)
        NativePreflight.require(node.packageName?.toString() == source.app, NativePreflight.Code.TARGET_APP_CHANGED)
        NativePreflight.require(node.actionList.any { it.id == AccessibilityNodeInfo.ACTION_SET_TEXT }, NativePreflight.Code.TEXT_ACTION_UNSUPPORTED)
        val live = temporaryTree(node, source.width, source.height, "target", source.targets.values).getJSONObject(0)
        val fields = targetFields(command)
        val required = (fields ?: setOf("text")) + setOf("id", "class", "package", "inputProtection", "enabled", "visible", "editable")
        NativePreflight.require(!unknown(selected[0], required) && !unknown(live, required), NativePreflight.Code.TARGET_STATE_CHANGED)
        NativePreflight.editableMismatch({ selected[0].opt(it)?.toString() }, { live.opt(it)?.toString() }, fields)
            ?.let { throw NativePreflight.Rejected(it) }
        return node
    }
}
