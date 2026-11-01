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

internal class NativeCapture(private val ui: UiAutomation, private val session: ExecutionSession, private val displaySize: () -> android.graphics.Point) {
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
    @Volatile private var lastEventType = 0
    @Volatile private var lastEventWindow = -1
    @Volatile private var lastContentChanges = 0
    init { ui.setOnAccessibilityEventListener { event ->
        if (eventGeneration.record(event.eventType)) {
            lastEventType = event.eventType
            lastEventWindow = event.windowId
            lastContentChanges = event.contentChangeTypes
            synchronized(eventSignal) { eventSignal.notifyAll() }
        }
    } }
    private data class Frame(val app: String, val sessionId: String, val width: Int, val height: Int, val windowId: Int,
                             val windows: List<CaptureWindow>, val nodes: JSONArray,
                             val targets: Map<String, AccessibilityNodeInfo>, val png: ByteArray)
    private data class Snapshot(val fingerprint: CaptureFingerprint, val nodes: JSONArray,
                                val targets: Map<String, AccessibilityNodeInfo>)
    internal inner class ActFrame internal constructor(
        val app: String, val width: Int, val height: Int, val windowId: Int,
        val windows: List<CaptureWindow>, val nodes: JSONArray,
        val targets: Map<String, AccessibilityNodeInfo>, val presentation: Long?, val generation: Long,
        val captureSeq: String, val invalidatedReads: Long,
    ) : java.io.Closeable {
        override fun close() = releaseTargets(targets)
        fun geometry() = TouchGeometry(windowId, windows, width, height)
    }

    /** A completed native presentation timestamp is independent of AX cache equality. */
    private fun presented(windowId: Int): Long? {
        val stats = ui.getWindowContentFrameStats(windowId) ?: return null
        if (stats.frameCount == 0) return null
        return stats.endTimeNano.takeIf { it > 0 && it != android.view.FrameStats.UNDEFINED_TIME_NANO }
    }

    fun actFrame(deadline: Long, pointer: Boolean, current: () -> Unit): ActFrame {
        current()
        val capture = seq.incrementAndGet().toString()
        if (pointer) syncInputSurface(capture, deadline, current)
        var invalidatedReads = 0L
        while (true) {
            current()
            val size = displaySize()
            val source = try { snapshot("act", (deadline - SystemClock.uptimeMillis()).coerceAtLeast(1), current, forceRefresh = true) }
            catch (change: CaptureGeneration.Invalidated) {
                // Discarded AX reads own no published handles or input. Keep
                // this frame's surface barrier: toggling the window observer
                // again can itself invalidate every subsequent read.
                if (invalidatedReads++ == 0L) android.util.Log.i("ViloxTiming",
                    "stage=act.capture-invalidated sessionId=${session.id} captureSeq=$capture " +
                        "reason=ax-generation before=${change.before} after=${change.after}")
                continue
            }
            var retained = false
            try {
                val presentation = if (pointer) presented(source.fingerprint.activeWindowId) else null
                current()
                if (size != displaySize()) throw StableCapture.Changed("display changed")
                clipTree(source.nodes, size.x, size.y)
                return ActFrame(source.fingerprint.app, size.x, size.y, source.fingerprint.activeWindowId,
                    source.fingerprint.windows, source.nodes, source.targets, presentation,
                    source.fingerprint.eventGeneration, capture, invalidatedReads).also { retained = true }
            } finally { if (!retained) releaseTargets(source.targets) }
        }
    }

    fun validateActFrame(frame: ActFrame, pointer: Boolean, nativeTarget: Boolean, current: () -> Unit) {
        current()
        NativePreflight.require(displaySize() == Point(frame.width, frame.height), NativePreflight.Code.VIEWPORT_CHANGED)
        ui.withActiveAccessibilityRoot { root ->
            NativePreflight.require(root?.windowId == frame.windowId && root.packageName?.toString() == frame.app,
                NativePreflight.Code.TARGET_WINDOW_CHANGED)
        }
        if (pointer) {
            frame.geometry().requireUnchanged(windows())
            val livePresentation = presented(frame.windowId)
            NativePreflight.require(frame.presentation != null && livePresentation != null &&
                livePresentation >= frame.presentation && (nativeTarget || livePresentation == frame.presentation),
                NativePreflight.Code.TARGET_STATE_CHANGED)
        }
        current()
    }

    fun waitActChange(generation: Long, deadline: Long, current: () -> Unit) {
        synchronized(eventSignal) {
            while (eventGeneration.get() == generation) {
                current()
                val remaining = deadline - SystemClock.uptimeMillis()
                if (remaining <= 0) return
                // A bounded control checkpoint keeps session cancellation timely;
                // it does not manufacture a readiness sample or a quiet interval.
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
    private class Budget(var nodes: Int = 0)

    private fun tree(node: AccessibilityNodeInfo?, width: Int, height: Int, capture: String,
                     path: String = "0", budget: Budget = Budget(), targets: MutableMap<String, AccessibilityNodeInfo>,
                     fresh: Boolean = false, clip: Boolean = true, deadline: Long = Long.MAX_VALUE, current: () -> Unit = {},
                     forceRefresh: Boolean = false): JSONArray {
        val result = JSONArray()
        if (node == null) { current(); return result }
        budget.nodes++
        targets["$capture:$path"] = node
        current()
        require(budget.nodes <= 10000 && path.count { it == '/' } < 64) { "capture tree exceeds budget" }
        if (fresh && SystemClock.uptimeMillis() >= deadline)
            throw StableCapture.Unavailable(StableCapture.Changed("tree read exhausted: nodes=${budget.nodes} depth=${path.count { it == '/' }}"))
        if (fresh && (forceRefresh || Build.VERSION.SDK_INT < 34) && !node.refresh()) throw StableCapture.Changed()
        val semantics = AccessibilityNodeInfoCompat.wrap(node)
        val showingHint = semantics.isShowingHintText
        val hint = semantics.hintText?.toString()
        val box = bounds(node)
        val clipped = if (clip) CaptureBounds.clip(box.left, box.top, box.right, box.bottom, width, height, node.isVisibleToUser)
            else CaptureBounds.Region(box.left, box.top, box.right, box.bottom, node.isVisibleToUser)
        val children = JSONArray()
        for (index in 0 until node.childCount) {
            val child = node.getChild(index)
            if (fresh && child == null) throw StableCapture.Changed()
            val found = tree(child, width, height, capture, "$path/$index", budget, targets, fresh, clip, deadline, current, forceRefresh)
            for (child in 0 until found.length()) children.put(found.get(child))
        }
        result.put(JSONObject().put("nodeId", "$capture:$path").put("id", node.viewIdResourceName ?: "")
            .put("text", TextEdit.exposedValue(node.text?.toString(), node.isEditable, showingHint))
            .put("class", node.className?.toString() ?: "").put("package", node.packageName?.toString() ?: "")
            .put("bounds", JSONArray(listOf(clipped.left, clipped.top, clipped.right, clipped.bottom)))
            .put("enabled", node.isEnabled).put("clickable", node.isClickable)
            .put("visible", clipped.visible)
            .put("focused", node.isFocused)
            .put("label", NativeSemantics.label(node.contentDescription?.toString(), node.text?.toString(), node.isEditable, node.isPassword, showingHint))
            .put("placeholder", hint)
            .put("hint", hint)
            .put("scrollable", node.isScrollable).put("selected", node.isSelected).put("editable", node.isEditable)
            .put("children", children))
        if (node.isEditable) result.getJSONObject(0).put("inputProtection", if (node.isPassword) "protected" else "public")
        if (node.isCheckable) result.getJSONObject(0).put("checked", node.isChecked)
        NativeSemantics.role(node.className?.toString() ?: "", node.isEditable)?.let { result.getJSONObject(0).put("role", it) }
        val unavailable = listOfNotNull(if (node.className == null) "class" else null, if (node.packageName == null) "package" else null)
        if (unavailable.isNotEmpty()) result.getJSONObject(0).put("unavailableFields", JSONArray(unavailable))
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
                               borrowed: Collection<AccessibilityNodeInfo> = emptyList()): JSONArray {
        val targets = linkedMapOf<String, AccessibilityNodeInfo>()
        return try { tree(node, width, height, capture, targets = targets) }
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

    @Suppress("DEPRECATION")
    private fun snapshot(capture: String, remaining: Long, current: () -> Unit, forceRefresh: Boolean = false): Snapshot {
        current()
        val deadline = SystemClock.uptimeMillis() + remaining
        val generation = eventGeneration.get()
        val sessionId = session.id
        // Framework caches may still contain a dismissed dialog or pre-IME
        // visibility. A fresh root uses batched prefetch after cache clearing;
        // only older public APIs require explicit per-node refresh.
        if (Build.VERSION.SDK_INT >= 34) ui.clearCache()
        val root = ui.rootInActiveWindow ?: throw StableCapture.Changed()
        val targets = mutableMapOf<String, AccessibilityNodeInfo>()
        var retained = false
        try {
            val nodes = tree(root, 0, 0, capture, targets = targets, fresh = true, clip = false, deadline = deadline, current = current, forceRefresh = forceRefresh)
            val windows = windows()
            current()
            val afterGeneration = eventGeneration.get()
            if (windows.none { it.id == root.windowId } || sessionId != session.id)
                throw StableCapture.Changed("capture=$capture rootWindow=${root.windowId} windows=${windows.map { it.id }} " +
                    "events=$generation->$afterGeneration lastType=$lastEventType lastWindow=$lastEventWindow " +
                    "contentChanges=$lastContentChanges sessionChanged=${sessionId != session.id}")
            if (generation != afterGeneration) throw CaptureGeneration.Invalidated(generation, afterGeneration)
            val fingerprint = CaptureFingerprint(sessionId, root.packageName?.toString() ?: "unknown", root.windowId,
                generation, windows, nodes.toString(), targets.toMap())
            return Snapshot(fingerprint, nodes, targets.toMap()).also { retained = true }
        } finally {
            if (!retained) releaseTargets(targets)
        }
    }

    private fun readSnapshot(capture: String, size: Point, current: () -> Unit): Snapshot = CaptureRead(
        SystemClock::uptimeMillis,
        { milliseconds -> current(); Thread.sleep(milliseconds); current() },
    ).read(3000) { remaining ->
        val source = snapshot(capture, remaining(), current)
        var accepted = false
        try {
            current()
            remaining()
            if (size != displaySize() || source.fingerprint.sessionId != session.id) throw StableCapture.Changed()
            source.also { accepted = true }
        } finally { if (!accepted) releaseTargets(source.targets) }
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
    fun candidate(current: () -> Unit = {}): JSONObject {
        current()
        val capture = seq.incrementAndGet().toString()
        val size = displaySize()
        require(size.x > 0 && size.y > 0) { "display geometry unavailable" }
        val source = readSnapshot(capture, size, current)
        try {
            current()
            val nodes = source.nodes
            clipTree(nodes, size.x, size.y)
            return JSONObject().put("treeStructure", "hierarchical").put("treeComplete", true).put("tree", nodes)
                .put("appContext", source.fingerprint.app).put("captureSeq", capture)
                .put("sessionId", source.fingerprint.sessionId)
                .put("viewport", JSONObject().put("physicalSize", JSONArray(listOf(size.x, size.y)))
                    .put("logicalSize", JSONArray(listOf(size.x, size.y)))
                    .put("orientation", if (size.x > size.y) "landscape" else "portrait")
                    .put("transform", JSONArray(listOf(1, 0, 0, 1, 0, 0))))
                .apply { if (source.fingerprint.windows.isNotEmpty())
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

    fun observe(projection: String, current: () -> Unit = {}): JSONObject {
        current()
        val capture = seq.incrementAndGet().toString()
        val size = displaySize()
        require(size.x > 0 && size.y > 0) { "display geometry unavailable" }
        if (projection == "tree") {
            val source = readSnapshot(capture, size, current)
            var retained = false
            try {
                current()
                if (size != displaySize()) throw StableCapture.Changed()
                clipTree(source.nodes, size.x, size.y)
                return publish(capture, projection, Frame(source.fingerprint.app, source.fingerprint.sessionId, size.x, size.y,
                    source.fingerprint.activeWindowId, source.fingerprint.windows, source.nodes, source.targets, byteArrayOf())).also { retained = true }
            } finally { if (!retained) releaseTargets(source.targets) }
        }
        if (projection == "pixels") {
            val sessionId = session.id
            val identity = ui.withActiveAccessibilityRoot { root ->
                requireNotNull(root) { "active App unavailable" }
                root.packageName.toString() to root.windowId
            }
            val windows = windows()
            val image = ui.takeScreenshot() ?: error("screenshot unavailable")
            try {
                current()
                val after = ui.withActiveAccessibilityRoot { root -> root?.packageName?.toString() to root?.windowId }
                if (identity != after || image.width != size.x || image.height != size.y || size != displaySize()) throw StableCapture.Changed()
                return publish(capture, projection, Frame(identity.first, sessionId, size.x, size.y, identity.second,
                    windows, JSONArray(), emptyMap(), png(image)))
            } finally { image.recycle() }
        }
        require(projection == "combined") { "unknown observation projection" }
        val stable = StableCapture(
            now = SystemClock::uptimeMillis,
            wait = { milliseconds -> current(); Thread.sleep(milliseconds); current() },
            sample = { remaining -> snapshot(capture, remaining, current) },
            screenshot = { current(); ui.takeScreenshot() ?: error("screenshot unavailable") },
            same = { before, after -> before.fingerprint == after.fingerprint },
            releaseState = { releaseTargets(it.targets) },
            releaseImage = { it.recycle() },
        ).read(3000) { it.fingerprint.nodeValues }
        val source = stable.state
        val image = stable.image
        var retained = false
        try {
            current()
            val peer = JSONArray(stable.peer)
            clipTree(source.nodes, image.width, image.height)
            clipTree(peer, image.width, image.height)
            return publish(capture, projection, Frame(source.fingerprint.app, source.fingerprint.sessionId, image.width, image.height,
                source.fingerprint.activeWindowId, source.fingerprint.windows, source.nodes, source.targets, png(image)), peer).also { retained = true }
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
        require(app in allowed) { "App outside explicit native scope" }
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
