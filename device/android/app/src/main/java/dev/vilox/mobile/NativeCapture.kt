package dev.vilox.mobile

import android.app.UiAutomation
import android.graphics.Point
import android.graphics.Rect
import android.graphics.Region
import android.graphics.RegionIterator
import android.os.Build
import android.os.SystemClock
import android.util.Base64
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

private fun systemTheme(): String {
    val mode = android.content.res.Resources.getSystem().configuration.uiMode and android.content.res.Configuration.UI_MODE_NIGHT_MASK
    return if (mode == android.content.res.Configuration.UI_MODE_NIGHT_YES) "dark" else "light"
}

private fun renderViewport(physicalWidth: Int, physicalHeight: Int): JSONObject {
    val metrics = android.content.res.Resources.getSystem().displayMetrics
    val density = if (metrics.density > 0f) metrics.density.toDouble() else 1.0
    val fontScale = if (metrics.scaledDensity > 0f) (metrics.scaledDensity / metrics.density).toDouble() else 1.0
    val logicalWidth = kotlin.math.round(physicalWidth / density).toInt().coerceAtLeast(1)
    val logicalHeight = kotlin.math.round(physicalHeight / density).toInt().coerceAtLeast(1)
    val scaleX = physicalWidth.toDouble() / logicalWidth.toDouble()
    val scaleY = physicalHeight.toDouble() / logicalHeight.toDouble()
    val locale = java.util.Locale.getDefault().toLanguageTag().ifBlank { "default" }
    return JSONObject()
        .put("physicalSize", JSONArray(listOf(physicalWidth, physicalHeight)))
        .put("logicalSize", JSONArray(listOf(logicalWidth, logicalHeight)))
        .put("orientation", if (physicalWidth > physicalHeight) "landscape" else "portrait")
        .put("transform", JSONArray(listOf(scaleX, 0, 0, scaleY, 0, 0)))
        .put("fontScale", fontScale)
        .put("locale", locale)
        .put("theme", systemTheme())
}

internal class NativeCapture(private val ui: UiAutomation, private val session: ExecutionSession,
    private val displayRotation: (() -> Int)? = null, private val displaySize: () -> android.graphics.Point,
    private val inScope: (String) -> Boolean) {
    private val seq = AtomicLong()
    // Synchronize the input surface before both target samples. From Android 12
    // the transaction barrier can exclude unrelated animations, such as a
    // persistent IME inset animation. Target stability is checked by NativeAct.
    private val syncInputTransactions = when {
        Build.VERSION.SDK_INT >= 31 -> UiAutomation::class.java.getMethod(
            "syncInputTransactions", Boolean::class.javaPrimitiveType)
        Build.VERSION.SDK_INT == 30 -> UiAutomation::class.java.getMethod("syncInputTransactions")
        else -> null
    }
    private val eventGeneration = CaptureGeneration()
    private val eventSignal = Object()
    private val descendantPrefetch = AccessibilityNodeInfo.FLAG_PREFETCH_DESCENDANTS_DEPTH_FIRST or
        AccessibilityNodeInfo.FLAG_PREFETCH_UNINTERRUPTIBLE
    init { ui.setOnAccessibilityEventListener { event ->
        if (eventGeneration.record(event.eventType, event.windowId, event.contentChangeTypes, event.eventTime)) {
            synchronized(eventSignal) { eventSignal.notifyAll() }
        }
    } }
    private data class Frame(val app: String, val sessionId: String, val width: Int, val height: Int, val windowId: Int,
                             val windows: List<CaptureWindow>, val nodes: JSONArray,
                             val targets: Map<String, AccessibilityNodeInfo>, val rotation: Int?,
                             val treeComplete: Boolean = true)
    private data class Snapshot(val fingerprint: CaptureFingerprint, val nodes: JSONArray,
                                val targets: Map<String, AccessibilityNodeInfo>, val treeComplete: Boolean = true)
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
        val targets: Map<String, AccessibilityNodeInfo>, presentationProbe: (() -> Long?)?, val generation: Long,
        val captureSeq: String, val invalidatedReads: Long, val rotation: Int?,
    ) : java.io.Closeable {
        // Frame windows and viewport are frozen; path points share this captured union.
        private val touchGeometry by lazy(LazyThreadSafetyMode.NONE) { TouchGeometry(windowId, windows, width, height) }
        // Frame statistics answer the coordinate-path question "has the window
        // presented anything new between these two samples". Selector targets
        // are admitted by identity and facts instead, so the query stays
        // on-demand: most samples never need it.
        val presentation: Long? by lazy(LazyThreadSafetyMode.NONE) { presentationProbe?.invoke() }
        override fun close() = releaseTargets(targets)
        fun geometry() = touchGeometry
    }

    /** A completed native presentation timestamp is independent of AX cache equality.
     *  The query is deferred until a consumer actually compares presentations:
     *  evaluating it during sampling would add a frame-stats round trip to
     *  every pointer sample even though selector targets never consume it.
     *  Missing statistics or a window with no completed frame stay null: a
     *  coordinate point has no identity, so its admission never treats absent
     *  presentation evidence as proof that nothing redrew. */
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
        val capture = seq.incrementAndGet().toString()
        var invalidatedReads = 0L
        var synchronizedSize: Point? = null
        var synchronizedRotation: Int? = null
        val started = SystemClock.elapsedRealtimeNanos()
        val timing = CaptureTiming(capture, "act")
        var completed = false
        fun invalidated(reason: String) {
            if (invalidatedReads++ == 0L || reason == "display-changed") android.util.Log.i("ViloxTiming",
                "stage=act.capture-invalidated sessionId=${session.id} captureSeq=$capture reason=$reason")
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
            val generation = eventGeneration.get()
            val source = try { snapshot("act", deadline, current, timing = timing) }
            catch (change: CaptureChanged) {
                // Missing/replaced AX nodes and a remeasured window matrix are
                // the same discarded read as an event-generation change.
                // snapshot releases its unpublished handles before throwing.
                invalidated("capture-changed")
                waitActChange(generation, deadline, current, change.rootMissing)
                continue
            }
            var retained = false
            try {
                val presentationProbe = if (pointer) ({ presented(source.fingerprint.activeWindowId) }) else null
                current()
                if (size != displaySize() || rotation != displayRotation?.invoke()) { invalidated("display-changed"); continue }
                clipTree(source.nodes, size.x, size.y)
                return ActFrame(source.fingerprint.app, size.x, size.y, source.fingerprint.activeWindowId,
                    source.fingerprint.windows, source.nodes, source.targets, presentationProbe,
                    source.fingerprint.eventGeneration, capture, invalidatedReads, rotation).also { retained = true; completed = true }
            } finally { if (!retained) releaseTargets(source.targets) }
        } } finally {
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

    fun waitActChange(generation: Long, deadline: Long, current: () -> Unit, waitFull: Boolean = false) {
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
            } else if (waitFull) {
                // A missing in-scope root is not a torn frame with a newer
                // event to consume: the window list itself has no candidate.
                // Spend the same 50ms control checkpoint before another full
                // window read, and still wake early on a real AX event.
                val remaining = deadline - SystemClock.uptimeMillis()
                if (remaining > 0) eventSignal.wait(minOf(remaining, 50))
            }
        }
        current()
    }

    fun generation(): Long = eventGeneration.get()

    fun actScreenshot(current: () -> Unit): ActScreenshot = observe("pixels", current).let {
        ActScreenshot(it.getString("screenshot"), it.getString("captureSeq"), it.getString("appContext"))
    }
    private val frames = linkedMapOf<String, Frame>()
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
            throw CaptureUnavailable(IllegalStateException("tree read exhausted: nodes=${budget.nodes} depth=${path.count { it == '/' }}"))
        if (fresh && Build.VERSION.SDK_INT < 34) {
            val started = SystemClock.elapsedRealtimeNanos()
            try { if (!node.refresh()) throw CaptureChanged("node_refresh_failed") }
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
            val child = try {
                try {
                    if (Build.VERSION.SDK_INT >= 33) node.getChild(index, descendantPrefetch) else node.getChild(index)
                } catch (_: NullPointerException) {
                    // The platform integrity check dereferences a vanished child
                    // while a window is being replaced; discard this frame.
                    throw CaptureChanged("child_lookup_unavailable")
                }
            } finally { budget.childLookup(SystemClock.elapsedRealtimeNanos() - childStarted) }
            if (fresh && child == null) throw CaptureChanged("child_unavailable")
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
    private fun <T> readWindows(pick: (List<AccessibilityWindowInfo>) -> T): Pair<List<CaptureWindow>, T> {
        val nativeWindows = ui.windows
        try {
            require(nativeWindows.size <= 128) { "capture window budget exceeded" }
            return nativeWindows.map { window ->
                val box = Rect().also { window.getBoundsInScreen(it) }
                val parent = window.parent
                val parentId = try { parent?.id } finally { parent?.recycle() }
                val childIds = (0 until window.childCount).map {
                    val child = window.getChild(it) ?: throw CaptureChanged()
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
            }.sortedWith(compareBy<CaptureWindow> { it.layer }.thenBy { it.id }) to pick(nativeWindows)
        } finally { nativeWindows.forEach { it.recycle() } }
    }

    private fun windows(): List<CaptureWindow> = readWindows { null }.first

    private fun syncInputSurface(capture: String, deadline: Long, current: () -> Unit) {
        val started = SystemClock.elapsedRealtimeNanos()
        try {
            current()
            try {
                if (Build.VERSION.SDK_INT >= 31) syncInputTransactions?.invoke(ui, false)
                else syncInputTransactions?.invoke(ui)
            }
            catch (error: InvocationTargetException) { throw error.targetException }
            current()
            if (SystemClock.uptimeMillis() >= deadline) throw CaptureUnavailable()
        } finally {
            android.util.Log.i("ViloxTiming", "stage=input.surface-sync sessionId=${session.id} captureSeq=$capture duration_ns=${SystemClock.elapsedRealtimeNanos() - started}")
        }
    }

    private fun windowFacts(windows: List<CaptureWindow>): JSONArray = JSONArray(windows.map { window ->
        JSONObject().put("id", window.id).put("type", window.type).put("layer", window.layer)
            .put("parentId", window.parentId ?: JSONObject.NULL).put("childIds", JSONArray(window.childIds))
            .put("bounds", JSONArray(window.bounds)).put("active", window.active).put("focused", window.focused)
            .put("accessibilityFocused", window.accessibilityFocused).put("title", window.title ?: JSONObject.NULL)
            .put("displayId", window.displayId).put("exactTouchRegion", window.exactTouchRegion)
            .put("touchRegion", JSONArray(window.touchRegion.map { JSONArray(it.toArray()) }))
    })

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
        var observedWindows: List<CaptureWindow>? = null
        var windowsMeasuredAtNs: Long? = null
        var cacheCleared = false
        val generation = eventGeneration.get()
        val sessionId = session.id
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
        timing?.stage = "windows"
        val (windows, found) = try { readWindows { selectObservationRoot(it, inScope) } }
            finally { timing?.let { it.windowsNs += SystemClock.elapsedRealtimeNanos() - stageStarted } }
        observedWindows = windows
        windowsMeasuredAtNs = SystemClock.elapsedRealtimeNanos()
        val root = found ?: throw CaptureChanged("root_unavailable", rootMissing = true)
        rootWindow = root.windowId
        val targets = mutableMapOf("$capture:0" to root)
        var retained = false
        try {
            timing?.stage = "tree"
            stageStarted = SystemClock.elapsedRealtimeNanos()
            val nodes = try { tree(root, 0, 0, capture, budget = budget, targets = targets, fresh = true, clip = false,
                deadline = deadline, current = current, fields = fields) }
            finally { timing?.let {
                it.treeNs += SystemClock.elapsedRealtimeNanos() - stageStarted
                it.nodeCount += budget.nodes; it.refreshCount += budget.refreshCount; it.refreshNs += budget.refreshNs
                it.childCount += budget.childCount; it.childNs += budget.childNs; it.childMaxNs = maxOf(it.childMaxNs, budget.childMaxNs)
                for (index in budget.childBins.indices) it.childBins[index] += budget.childBins[index]
            } }
            timing?.stage = "consistency"
            current()
            val fingerprint = CaptureFingerprint(sessionId, root.packageName?.toString() ?: "unknown", root.windowId,
                eventGeneration.get(), windows)
            return Snapshot(fingerprint, nodes, targets.toMap()).also { retained = true; outcome = "completed" }
        } finally {
            if (!retained) releaseTargets(targets)
        }
        } catch (error: CaptureChanged) {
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
                .put("rootWindowId", rootWindow ?: JSONObject.NULL).put("visitedNodeCount", budget.nodes)
                .put("childLookupCount", budget.childCount).put("childLookupNs", budget.childNs).put("childLookupMaxNs", budget.childMaxNs)
                .put("childLookupBins", childLookupBins(budget.childBins))
                // Both matrices are actual SDK queries. Equality includes the
                // complete routing, hierarchy and focus facts above.
                .put("windowsMeasuredAtNs", windowsMeasuredAtNs ?: JSONObject.NULL)
                .put("observedWindows", observedWindows?.let(::windowFacts) ?: JSONObject.NULL)
                .put("rootIdentityRevalidated", outcome == "completed")
                // Latest hints may be newer than the event captured by this read.
                .put("latestEventType", latest.type).put("latestEventWindow", latest.windowId)
                .put("latestContentChanges", latest.contentChanges).put("latestEventTimeMs", latest.timeMs).toString())
        }
    }

    private fun readSnapshot(capture: String, size: Point, current: () -> Unit, fields: Set<String>? = null,
                             timing: CaptureTiming): Snapshot {
        while (true) {
            val generation = eventGeneration.get()
            val source = try { snapshot(capture, null, current, fields = fields, timing = timing) }
                catch (change: CaptureChanged) {
                    // A missing in-scope root is a stable observation fact, not
                    // a torn frame. Return an empty observation with an unknown
                    // app context so case deadlines continue polling in the
                    // Engine instead of burning device time on transport 409s.
                    if (change.rootMissing) {
                        return Snapshot(CaptureFingerprint(session.id, "unknown", -1,
                            eventGeneration.get(), emptyList()), JSONArray(), emptyMap(), treeComplete = false)
                    }
                    // A published read observes the same replacement window as
                    // action readiness. Discard the torn frame and wait for a
                    // real event/checkpoint instead of returning a transient 409.
                    waitActChange(generation, SystemClock.uptimeMillis() + 50, current, change.rootMissing)
                    continue
                }
            var accepted = false
            try {
                current()
                if (size != displaySize()) throw CaptureChanged("display_changed")
                accepted = true
                return source
            } finally { if (!accepted) releaseTargets(source.targets) }
        }
    }

    private inline fun <Value> timedRead(projection: String, current: () -> Unit,
                                         read: (String, CaptureTiming) -> Value): Value {
        val capture = seq.incrementAndGet().toString()
        val started = SystemClock.elapsedRealtimeNanos()
        val timing = CaptureTiming(capture, projection)
        var outcome = "failed"
        try { current(); return read(capture, timing).also { outcome = "completed" } }
        catch (error: ReadAbandoned) { outcome = "abandoned"; throw error }
        catch (error: ExecutionSession.Stopped) { outcome = "session_stopping"; throw error }
        catch (error: NativeActAbort) { outcome = error.code; throw error }
        catch (error: CaptureChanged) { outcome = "capture_changed"; throw error }
        catch (error: CaptureUnavailable) { outcome = "capture_unavailable"; throw error }
        finally {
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
            return@timedRead JSONObject().put("treeStructure", "hierarchical").put("treeComplete", source.treeComplete).put("tree", nodes)
                .put("appContext", source.fingerprint.app).put("captureSeq", capture)
                .put("sessionId", source.fingerprint.sessionId)
                .put("viewport", renderViewport(size.x, size.y))
                .apply { if ((fields == null || "keyboardVisible" in fields) && source.fingerprint.windows.isNotEmpty())
                    put("keyboardVisible", source.fingerprint.windows.any { it.type == AccessibilityWindowInfo.TYPE_INPUT_METHOD }) }
        } finally { releaseTargets(source.targets) }
    }

    private fun publish(capture: String, projection: String, timing: CaptureTiming, frame: Frame, screenshot: String? = null): JSONObject {
        val result = JSONObject().put("projection", projection)
            .put("appContext", frame.app).put("captureSeq", capture).put("sessionId", frame.sessionId)
            .put("viewport", renderViewport(frame.width, frame.height))
        if (projection != "pixels") result.put("treeStructure", "hierarchical").put("treeComplete", frame.treeComplete)
            .put("tree", frame.nodes).put("keyboardVisible", frame.windows.any { it.type == AccessibilityWindowInfo.TYPE_INPUT_METHOD })
        if (screenshot != null) {
            result.put("screenshot", screenshot)
            result.put("screenReadMs", timing.screenshotNs / 1_000_000)
            result.put("screenEncodeMs", timing.encodeNs / 1_000_000)
        }
        synchronized(frames) {
            frames[capture] = frame
            while (frames.size > 16) frames.remove(frames.keys.first())?.let {
                releaseTargets(it.targets, frames.values.flatMap { kept -> kept.targets.values })
            }
        }
        return result
    }

    // The retained frame authorizes input using native targets and geometry.
    // Only the outgoing observation needs the screenshot bytes.
    private class ScreenshotBuffer : ByteArrayOutputStream() {
        fun base64(): String {
            require(count <= 32 * 1024 * 1024) { "capture screenshot exceeds budget" }
            return Base64.encodeToString(buf, 0, count, Base64.NO_WRAP)
        }
    }

    private fun readScreenshot(current: () -> Unit, timing: CaptureTiming): android.graphics.Bitmap {
        current()
        timing.stage = "screenshot"
        val started = SystemClock.elapsedRealtimeNanos()
        timing.screenshotCount++
        return try { ui.takeScreenshot() ?: error("screenshot unavailable") }
        finally { timing.screenshotNs += SystemClock.elapsedRealtimeNanos() - started }
    }

    private fun encodeScreenshot(image: android.graphics.Bitmap, current: () -> Unit, timing: CaptureTiming): String {
        current()
        timing.stage = "png"
        val started = SystemClock.elapsedRealtimeNanos()
        timing.encodeCount++
        val output = ScreenshotBuffer()
        try {
            check(image.compress(android.graphics.Bitmap.CompressFormat.PNG, 100, output))
        } finally { timing.encodeNs += SystemClock.elapsedRealtimeNanos() - started }
        current()
        return output.base64()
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
                if (size != displaySize()) throw CaptureChanged("display_changed")
                clipTree(source.nodes, size.x, size.y)
                timing.stage = "publish"
                return@timedRead publish(capture, projection, timing, Frame(source.fingerprint.app, source.fingerprint.sessionId, size.x, size.y,
                    source.fingerprint.activeWindowId, source.fingerprint.windows, source.nodes, source.targets, rotation,
                    source.treeComplete)).also { retained = true }
            } finally { if (!retained) releaseTargets(source.targets) }
        }
        if (projection == "pixels") {
            val sessionId = session.id
            timing.stage = "root"
            val rootStarted = SystemClock.elapsedRealtimeNanos()
            val identity = try { ui.withObservationRoot(inScope) { root ->
                requireNotNull(root) { "active App unavailable" }
                root.packageName.toString() to root.windowId
            } } finally { timing.rootNs += SystemClock.elapsedRealtimeNanos() - rootStarted }
            timing.stage = "windows"
            val windowsStarted = SystemClock.elapsedRealtimeNanos()
            val windows = try { windows() } finally { timing.windowsNs += SystemClock.elapsedRealtimeNanos() - windowsStarted }
            val image = readScreenshot(current, timing)
            try {
                current()
                timing.stage = "consistency"
                if (image.width != size.x || image.height != size.y || size != displaySize()) throw CaptureChanged("display_changed")
                val encoded = encodeScreenshot(image, current, timing)
                timing.stage = "publish"
                return@timedRead publish(capture, projection, timing, Frame(identity.first, sessionId, size.x, size.y, identity.second,
                    windows, JSONArray(), emptyMap(), rotation, treeComplete = false), encoded)
            } finally { image.recycle() }
        }
        require(projection == "combined") { "unknown observation projection" }
        val source = readSnapshot(capture, size, current, timing = timing)
        val image = readScreenshot(current, timing)
        var retained = false
        try {
            current()
            if (size != displaySize() || image.width != size.x || image.height != size.y) throw CaptureChanged("display_changed")
            clipTree(source.nodes, image.width, image.height)
            val encoded = encodeScreenshot(image, current, timing)
            timing.stage = "publish"
            return@timedRead publish(capture, projection, timing, Frame(source.fingerprint.app, source.fingerprint.sessionId, image.width, image.height,
                source.fingerprint.activeWindowId, source.fingerprint.windows, source.nodes, source.targets, rotation,
                source.treeComplete), encoded).also { retained = true }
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
        }
    }

    private fun frame(command: JSONObject): Frame = NativePreflight.stage(NativePreflight.Code.CAPTURE_FRAME_INVALID) {
        val given = command.optJSONObject("observation") ?: error("observation required")
        synchronized(frames) { frames[given.getString("captureSeq")] } ?: error("capture expired")
    }

    fun validate(command: JSONObject, current: () -> Unit) {
        current()
        val params = command.getJSONObject("params")
        val app = params.getString("app")
        val operation = command.getString("operation")
        if (operation in listOf("launch", "terminate")) return
        if (operation == "key") {
            // Key input has no coordinate or captured-node authority: it is
            // delivered to the live focused target, so a captured frame is
            // neither required nor meaningful here.
            return
        }
        val source = frame(command)
        NativePreflight.require(source.app == app, NativePreflight.Code.APP_CONTEXT_CHANGED)
        if (operation == "type") return
        val size = NativePreflight.stage(NativePreflight.Code.VIEWPORT_CHANGED) { displaySize() }
        NativePreflight.require(source.width == size.x && source.height == size.y, NativePreflight.Code.VIEWPORT_CHANGED)
        val pointer = operation in listOf("tap", "longPress", "doubleTap", "swipe", "gesture", "drag", "pinch")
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
            .put("targetBounds", selected?.optJSONArray("bounds") ?: JSONObject.NULL)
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
    private fun touchGeometry(source: Frame) = TouchGeometry(source.windowId, source.windows, source.width, source.height)

    fun point(params: JSONObject, command: JSONObject): Pair<Float, Float> {
        val source = frame(command)
        val geometry = touchGeometry(source)
        if (params.has("x") && params.has("y")) {
            val x = params.getDouble("x"); val y = params.getDouble("y")
            geometry.at(x, y)
            return x.toFloat() to y.toFloat()
        }
        val selected = select(source.nodes, params.getJSONObject("selector"))
        NativePreflight.require(selected.size == 1, NativePreflight.Code.SELECTOR_NOT_UNIQUE)
        NativePreflight.require(selected[0].getBoolean("enabled"), NativePreflight.Code.TARGET_NOT_ENABLED)
        NativePreflight.require(selected[0].getBoolean("visible"), NativePreflight.Code.TARGET_NOT_VISIBLE)
        val box = selected[0].getJSONArray("bounds")
        require(box.getInt(2) > box.getInt(0) && box.getInt(3) > box.getInt(1)) { "selected element outside viewport" }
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

    /** Return the retained editable node for this capture. */
    fun editableTarget(params: JSONObject, command: JSONObject): AccessibilityNodeInfo {
        val source = frame(command)
        val selected = select(source.nodes, params.getJSONObject("selector"))
        NativePreflight.require(selected.size == 1, NativePreflight.Code.SELECTOR_NOT_UNIQUE)
        NativePreflight.require(selected[0].getBoolean("enabled"), NativePreflight.Code.TARGET_NOT_ENABLED)
        NativePreflight.require(selected[0].getBoolean("visible"), NativePreflight.Code.TARGET_NOT_VISIBLE)
        val node = source.targets[selected[0].getString("nodeId")] ?: error("target handle missing")
        require(node.refresh()) { "target handle expired" }
        NativePreflight.require(node.isEditable, NativePreflight.Code.TARGET_NOT_EDITABLE)
        NativePreflight.require(node.isVisibleToUser, NativePreflight.Code.TARGET_NOT_VISIBLE)
        NativePreflight.require(node.isEnabled, NativePreflight.Code.TARGET_NOT_ENABLED)
        NativePreflight.require(TextInput.supported(node, params.optBoolean("replace", false)),
            NativePreflight.Code.TEXT_ACTION_UNSUPPORTED)
        return node
    }
}
