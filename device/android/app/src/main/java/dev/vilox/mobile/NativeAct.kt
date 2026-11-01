package dev.vilox.mobile

import android.os.SystemClock
import android.util.Log
import dev.vilox.mobile.protocol.*
import org.json.JSONArray
import org.json.JSONObject

internal class NativeActAbort(val code: String) : IllegalStateException(code)
internal data class ActFrame(
    val app: String, val width: Int, val height: Int, val windowId: Int,
    val nodes: JSONArray, val identities: Map<String, Any>, val presentation: Long?, val generation: Long,
    val geometry: () -> TouchGeometry, val closeFrame: () -> Unit,
    val captureSeq: String, val invalidatedReads: Long = 0,
) : java.io.Closeable { override fun close() = closeFrame() }
internal data class ActScreenshot(val screenshot: String, val captureSeq: String, val app: String)
internal data class ActTarget(val frame: ActFrame, val node: JSONObject?, val point: Pair<Float, Float>?, val bounds: TouchRect?,
                              val allowDescendantHit: Boolean = false) {
    val ref: String? get() = node?.getString("nodeId")
    fun info() = bounds?.let { NativeActTargetInfo(it.toArray().map(Int::toLong), if (node == null) 0 else 1,
        ref, point?.let { listOf(it.first.toDouble(), it.second.toDouble()) }) }
}
internal interface ActDriver {
    fun sample(pointer: Boolean, deadline: Long, current: () -> Unit): ActFrame
    fun check(target: ActTarget, current: () -> Unit)
    fun input(action: NativeActAction, target: ActTarget?, destination: ActTarget?, current: () -> Unit): InputCompletion
    fun value(target: ActTarget, current: () -> Unit): Pair<String, Boolean>?
    fun awaitChange(generation: Long, deadline: Long, current: () -> Unit)
    fun screenshot(current: () -> Unit): ActScreenshot
}

/** One deadline and one owned input path. Only observation is retried. */
internal class NativeAct(private val driver: ActDriver, private val now: () -> Long = SystemClock::uptimeMillis) {
    private data class Ready(val frame: ActFrame, val target: ActTarget?, val destination: ActTarget? = null)
    fun run(requested: NativeActRequest, current: () -> Unit): NativeActResult {
        // Schema defaults describe semantic input durations; JSON validation
        // does not populate omitted fields. Normalize once before the driver.
        val request = requested.copy(action = when (requested.action.kind) {
            "longPress" -> requested.action.copy(durationMs = requested.action.durationMs ?: 1500)
            "pinch" -> requested.action.copy(durationMs = requested.action.durationMs ?: 400)
            else -> requested.action
        })
        val start = now()
        val deadline = if (request.timeoutMs > Long.MAX_VALUE - start) Long.MAX_VALUE else start + request.timeoutMs
        var resolveMs = 0L; var waitMs = 0L; var actMs = 0L; var verifyMs = 0L
        var effect = "not_applied"
        var targetInfo: NativeActTargetInfo? = null
        var candidates: List<NativeActCandidate>? = null
        var after: NativeActAfter? = null
        var before: JSONArray? = null
        var chosen: ActTarget? = null
        var destination: ActTarget? = null
        var scrollInputAttempts = 0L
        var scrollInputsCompleted = 0L
        var lastScrollFrame: JSONObject? = null
        var terminalFailure: String? = null
        val retained = mutableListOf<ActFrame>()
        var invalidatedReads = 0L
        var phase = "resolve"
        var phaseStarted = start
        fun check() {
            try { current() } catch (_: ExecutionSession.Stopped) { throw NativeActAbort("CANCELLED") }
                catch (_: ReadAbandoned) { throw NativeActAbort("CANCELLED") }
            if (now() >= deadline) throw NativeActAbort("TIMEOUT")
        }
        fun sample(pointer: Boolean): ActFrame {
            check()
            return driver.sample(pointer, deadline, ::check).also { frame ->
                invalidatedReads += frame.invalidatedReads
                retained.add(frame)
                // Keep the two compared samples and the original live handle
                // used for readback, rather than every observation until timeout.
                retained.toList().dropLast(2).forEach { old ->
                    if (old !== chosen?.frame && old !== destination?.frame) { retained.remove(old); old.close() }
                }
                if (frame.app != request.app) throw NativeActAbort("APP_NOT_FOREGROUND")
            }
        }
        fun select(frame: ActFrame, selector: JSONObject) = try { NativeSelector(frame.nodes, ::check).resolve(selector) }
            catch (error: IllegalArgumentException) { throw NativeActAbort(if (error.message == "selector facts unavailable") "TARGET_FACT_UNAVAILABLE" else "INVALID_REQUEST") }
        fun target(frame: ActFrame, spec: NativeActTarget, pointer: Boolean, actionable: Boolean = true): ActTarget? {
            if (spec.point != null) {
                val point = spec.point[0].toFloat() to spec.point[1].toFloat()
                val box = if (pointer) try { frame.geometry().at(spec.point[0], spec.point[1]) }
                    catch (error: NativePreflight.Rejected) { throw NativeActAbort("TARGET_FACT_UNAVAILABLE") }
                    catch (_: Exception) { throw NativeActAbort("TARGET_COVERED") }
                    else TouchRect(0, 0, frame.width, frame.height)
                return ActTarget(frame, null, point, box)
            }
            val selector = JSONObject(requireNotNull(spec.selector).toString())
            val matches = select(frame, selector)
            if (matches.size > 1) {
                targetInfo = NativeActTargetInfo(listOf(0, 0, 0, 0), matches.size.toLong())
                candidates = matches.take(16).mapNotNull { node ->
                    if (NativeNodeFacts.value(node, "bounds") !is JSONArray) null else NativeActCandidate(bounds(node).toArray().map(Int::toLong),
                        NativeNodeFacts.value(node, "id") as? String, NativeNodeFacts.value(node, "text") as? String,
                        NativeNodeFacts.value(node, "label") as? String, NativeNodeFacts.value(node, "class") as? String, node.getString("nodeId"))
                }
                throw NativeActAbort("AMBIGUOUS")
            }
            val node = matches.singleOrNull() ?: run {
                targetInfo = NativeActTargetInfo(listOf(0, 0, 0, 0), 0)
                return null
            }
            if (!actionable || request.action.kind == "setChecked" && knownBoolean(node, "checked") == request.action.checked) {
                // Ensuring an existing checked state is a read. It needs no
                // pointer authority or visible/enabled/geometry admission.
                val box = (NativeNodeFacts.value(node, "bounds") as? JSONArray)?.let {
                    TouchRect(it.getInt(0), it.getInt(1), it.getInt(2), it.getInt(3))
                }
                return ActTarget(frame, node, null, box)
            }
            val rawBounds = bounds(node)
            targetInfo = NativeActTargetInfo(rawBounds.toArray().map(Int::toLong), 1, node.getString("nodeId"))
            if (!knownBoolean(node, "visible") || !rawBounds.nonempty) return null
            if (!knownBoolean(node, "enabled")) return null
            // A directional gesture uses its declared region, including custom
            // views without AX scroll actions. Its safe point and its whole
            // path must come from the same clipped, reachable rectangle.
            val scrollContainer = request.action.kind == "scrollUntil" || request.action.kind == "swipe" && request.action.to == null
            var box = if (scrollContainer) clipped(frame, node) ?: return null else rawBounds
            val point = if (pointer) try {
                val geometry = frame.geometry()
                if (scrollContainer) box = geometry.target(box)
                geometry.point(box)
            } catch (error: NativePreflight.Rejected) { throw NativeActAbort("TARGET_FACT_UNAVAILABLE") }
                catch (_: Exception) { throw NativeActAbort("TARGET_COVERED") } else null
            return ActTarget(frame, node, point, box, allowDescendantHit = scrollContainer)
        }
        fun equivalent(a: ActTarget, b: ActTarget): Boolean {
            if (a.frame.width != b.frame.width || a.frame.height != b.frame.height || a.frame.windowId != b.frame.windowId) return false
            if (a.bounds != b.bounds || a.point != b.point || a.ref != b.ref) return false
            if (a.ref != null) {
                val identity = a.frame.identities[a.ref] ?: throw NativeActAbort("TARGET_FACT_UNAVAILABLE")
                val nextIdentity = b.frame.identities[b.ref] ?: throw NativeActAbort("TARGET_FACT_UNAVAILABLE")
                if (identity != nextIdentity) return false
            }
            // A child spinner, counter or list row is not the selected native
            // target's state. Both selectors have already been resolved again;
            // compare the same target facts that the final live guard checks.
            return NativeNodeFacts.targetFields.all { field ->
                a.node?.let { NativeNodeFacts.value(it, field) }?.toString() ==
                    b.node?.let { NativeNodeFacts.value(it, field) }?.toString()
            }
        }
        fun presented(a: ActTarget, b: ActTarget): Boolean {
            val before = a.frame.presentation ?: return false
            val after = b.frame.presentation ?: return false
            // FrameStats belongs to the entire window. A completed newer
            // frame can be an unrelated animation; it cannot replace target
            // identity, geometry, selector resolution or the live input guard.
            // A point has no native identity, so retain its window-wide guard.
            return after >= before && (a.node != null && b.node != null || after == before)
        }
        fun scrollVisible(frame: ActFrame): Boolean {
            val summary = JSONObject().put("event", "scroll_until_frame").put("phase", "predicate")
                .put("actionId", request.actionId).put("sessionId", request.sessionId).put("sequence", request.sequence)
                .put("captureSeq", frame.captureSeq).put("timeMs", now()).put("viewport", JSONArray(listOf(frame.width, frame.height)))
                .put("regionMatchCount", JSONObject.NULL).put("untilMatchCount", JSONObject.NULL).put("nativeVisible", JSONObject.NULL)
                .put("ancestorClip", JSONObject.NULL).put("effectiveRect", JSONObject.NULL).put("clipEvaluated", false)
                // ActFrame owns routing geometry, but does not expose an IME identity or rectangle.
                .put("keyboardKnown", false).put("keyboardVisible", JSONObject.NULL).put("keyboardRects", JSONObject.NULL)
                .put("inputAttemptCount", scrollInputAttempts).put("inputCount", scrollInputsCompleted)
                .put("inputCountBasis", "completed_swipe_calls").put("decision", "error")
            lastScrollFrame = summary
            try {
                val until = JSONObject(requireNotNull(request.action.until).toString())
                val selector = request.target?.selector?.let { ancestor ->
                    JSONObject().put("kind", "descendant").put("ancestor", JSONObject(ancestor.toString())).put("locator", until)
                } ?: until
                request.target?.let { region ->
                    val regions = select(frame, JSONObject((region.selector ?: throw NativeActAbort("TARGET_REQUIRED")).toString()))
                    summary.put("regionMatchCount", regions.size)
                    if (regions.size > 1) throw NativeActAbort("AMBIGUOUS")
                    if (regions.isEmpty()) { summary.put("decision", "continue"); return false }
                }
                val found = select(frame, selector)
                summary.put("untilMatchCount", found.size)
                if (found.size > 1) throw NativeActAbort("AMBIGUOUS")
                val node = found.singleOrNull() ?: run { summary.put("decision", "continue"); return false }
                val visible = knownBoolean(node, "visible")
                summary.put("nativeVisible", visible)
                if (!visible) { summary.put("decision", "continue"); return false }
                summary.put("clipEvaluated", true)
                val box = clipped(frame, node) ?: run { summary.put("decision", "continue"); return false }
                summary.put("ancestorClip", JSONArray(box.toArray().toList()))
                val geometry = try { frame.geometry() }
                    catch (_: NativePreflight.Rejected) { throw NativeActAbort("TARGET_FACT_UNAVAILABLE") }
                return try {
                    val reachable = geometry.target(box)
                    summary.put("effectiveRect", JSONArray(reachable.toArray().toList())).put("decision", "satisfied")
                    true
                } catch (_: IllegalArgumentException) { summary.put("decision", "continue"); false } // No uncovered owned intersection.
            } finally { Log.i("ViloxTiming", summary.toString()) }
        }
        fun ready(initial: ActFrame, spec: NativeActTarget, pointer: Boolean,
                  to: NativeActTarget? = null): Ready {
            var frame = initial
            while (true) {
                check()
                if (request.action.kind == "scrollUntil" && scrollVisible(frame)) return Ready(frame, null)
                val first = target(frame, spec, pointer)
                if (first != null) {
                    if (request.action.kind == "setChecked" && checked(first) == request.action.checked) return Ready(frame, first)
                    // Both samples synchronize the input surface, clear AX
                    // caches and compare the selected native target itself.
                    val invalidationsBeforeSample = invalidatedReads
                    val nextFrame = sample(pointer)
                    if (request.action.kind == "scrollUntil" && scrollVisible(nextFrame)) return Ready(nextFrame, null)
                    val next = target(nextFrame, spec, pointer)
                    if (next != null && request.action.kind == "setChecked" && checked(next) == request.action.checked) return Ready(nextFrame, next)
                    val oldDestination = to?.let { target(frame, it, pointer) }
                    val newDestination = to?.let { target(nextFrame, it, pointer) }
                    val sameDestination = to == null || oldDestination != null && newDestination != null && equivalent(oldDestination, newDestination)
                    if (next != null && equivalent(first, next) && sameDestination && (!pointer ||
                            presented(first, next) && (to == null || presented(oldDestination!!, newDestination!!))))
                        return Ready(nextFrame, next, newDestination)
                    frame = nextFrame
                    // A target changed across an invalidated read. Its event
                    // already happened: rebuild the pair without waiting for
                    // another event. Equal live target facts need no such wait.
                    if (invalidatedReads != invalidationsBeforeSample) continue
                }
                driver.awaitChange(frame.generation, deadline, ::check)
                frame = sample(pointer)
            }
        }
        try {
            for (selector in listOf(request.target?.selector, request.action.to?.selector, request.action.until, request.verify?.selector))
                selector?.let { NativeSelector.validatePortable(JSONObject(it.toString())) }
            if (request.verify?.kind in setOf("gone", "valueEquals") && request.target?.selector == null)
                throw NativeActAbort("INVALID_REQUEST")
            val kind = request.action.kind
            if (kind in setOf("type", "key") && request.target?.point != null) throw NativeActAbort("INVALID_REQUEST")
            var pointer = kind in setOf("tap", "longPress", "doubleTap", "swipe", "drag", "pinch", "setChecked", "scrollUntil")
            val resolving = now()
            if (kind !in setOf("key", "scrollUntil") && request.target == null) throw NativeActAbort("TARGET_REQUIRED")
            var inputTarget = request.target
            var scrollNeedsInput = false
            // Ensuring an existing state and checking a zero-swipe search do
            // not require pointer authority when they need no input at all.
            var frame = sample(pointer && kind !in setOf("setChecked", "scrollUntil"))
            before = JSONArray(frame.nodes.toString())
            if (kind == "setChecked") {
                val currentTarget = target(frame, request.target!!, false)
                pointer = currentTarget == null || checked(currentTarget) != request.action.checked
                if (pointer) frame = sample(true)
            } else if (kind == "scrollUntil") {
                scrollNeedsInput = !scrollVisible(frame) && request.action.maxSwipes != 0L
                pointer = scrollNeedsInput
                if (scrollNeedsInput) {
                    // Resolve this predicate afresh in every frame. It accepts
                    // one proven native container, never an arbitrary root or
                    // the first match in a hierarchy with several containers.
                    if (inputTarget == null) inputTarget = NativeActTarget(selector = kotlinx.serialization.json.Json.parseToJsonElement("""{"scrollable":true}"""))
                    frame = sample(true)
                }
            }
            if (kind != "scrollUntil") inputTarget?.let { target(frame, it, pointer) }
            resolveMs = now() - resolving
            val waiting = now()
            phase = "wait"; phaseStarted = waiting
            if ((kind != "key" || inputTarget != null) && (kind != "scrollUntil" || scrollNeedsInput)) {
                val resolved = ready(frame, inputTarget!!, pointer, if (kind == "drag" || kind == "swipe") request.action.to else null)
                frame = resolved.frame; chosen = resolved.target; destination = resolved.destination
                targetInfo = chosen?.info()
            }
            waitMs = now() - waiting
            check()
            chosen?.let { if (kind != "setChecked" || checked(it) != request.action.checked) driver.check(it, ::check) }
            destination?.let { driver.check(it, ::check) }
            val acting = now()
            phase = "act"; phaseStarted = acting
            try {
                if (kind == "scrollUntil") {
                    var swipes = 0L
                    var searchFrame = frame
                    while (true) {
                        check()
                        if (scrollVisible(searchFrame)) break
                        if (request.action.maxSwipes != null && swipes >= request.action.maxSwipes) throw NativeActAbort("SCROLL_EXHAUSTED")
                        if (chosen?.frame !== searchFrame || chosen?.point == null) {
                            val resolved = ready(sample(true), inputTarget!!, true)
                            chosen = resolved.target; searchFrame = resolved.frame
                            targetInfo = chosen?.info()
                            continue
                        }
                        driver.check(chosen!!, ::check)
                        scrollInputAttempts++
                        val completion = driver.input(request.action.copy(kind = "swipe"), chosen, null, ::check)
                        if (completion.effect != "not_applied") effect = completion.effect
                        if (completion.status != "completed") throw NativeActAbort(inputFailure(completion))
                        scrollInputsCompleted++
                        swipes++
                        searchFrame = sample(false)
                    }
                } else if (kind == "setChecked" && checked(chosen) == request.action.checked) {
                    // Ensuring an already-held state needs no input event.
                } else {
                    if (kind == "setChecked" && chosen!!.point == null) {
                        chosen = ready(sample(true), request.target!!, true).target
                        driver.check(chosen!!, ::check)
                    }
                    val completion = driver.input(request.action, chosen, destination, ::check)
                    effect = completion.effect
                    if (completion.status != "completed") throw NativeActAbort(inputFailure(completion))
                }
            } finally { actMs = now() - acting }
            val verifying = now()
            phase = "verify"; phaseStarted = verifying
            try {
                val verify = request.verify
                val mustVerify = kind == "setChecked" || verify != null && verify.kind != "none"
                while (mustVerify) {
                    check()
                    val checkedMatches = if (kind == "setChecked") {
                        val fresh = sample(false)
                        val found = target(fresh, request.target!!, false, actionable = false)
                        found?.ref == chosen?.ref && fresh.identities[found?.ref] == chosen?.frame?.identities[chosen?.ref] &&
                            found != null && checked(found) == request.action.checked
                    } else true
                    val matched = checkedMatches && when (verify?.kind ?: "none") {
                        "none" -> true
                        "valueEquals" -> {
                            val value = chosen?.let { driver.value(it, ::check) }
                            if (value?.second == true) throw NativeActAbort("TARGET_FACT_UNAVAILABLE")
                            value != null && value.first == verify!!.value
                        }
                        "gone" -> {
                            val fresh = sample(false)
                            val selector = request.target?.selector ?: throw NativeActAbort("INVALID_REQUEST")
                            select(fresh, JSONObject(selector.toString())).none { knownBoolean(it, "visible") }
                        }
                        "appears" -> {
                            val fresh = sample(false)
                            val found = select(fresh, JSONObject(verify!!.selector!!.toString()))
                            if (found.size > 1) throw NativeActAbort("AMBIGUOUS")
                            found.singleOrNull()?.let { knownBoolean(it, "visible") } == true
                        }
                        else -> false
                    }
                    if (matched) break
                    driver.awaitChange(retained.last().generation, deadline, ::check)
                }
            } finally { verifyMs = now() - verifying }
            phase = "capture"
            when (request.capture ?: "none") {
                "afterScreenshot" -> try {
                    val image = driver.screenshot(::check)
                    if (image.app != request.app) throw NativeActAbort("APP_NOT_FOREGROUND")
                    after = NativeActAfter(screenshot = image.screenshot, captureSeq = image.captureSeq, appContext = image.app)
                    check()
                }
                    catch (error: NativeActAbort) { throw error }
                    catch (_: Exception) { throw NativeActAbort("CAPTURE_FAILED") }
                "afterTreeDiff" -> try {
                    val fresh = sample(false)
                    val changes = diff(before!!, fresh.nodes, ::check)
                    after = NativeActAfter(treeDiff = changes.take(500), treeDiffTruncated = changes.size > 500,
                        captureSeq = fresh.captureSeq, appContext = fresh.app)
                }
                    catch (error: NativeActAbort) { throw error }
                    catch (_: Exception) { throw NativeActAbort("CAPTURE_FAILED") }
            }
            return NativeActResult(request.actionId, request.sessionId, effect, target = targetInfo,
                timing = NativeActTiming(resolveMs, waitMs, actMs, verifyMs), after = after)
        } catch (error: Exception) {
            when (phase) {
                "resolve" -> resolveMs = now() - phaseStarted
                "wait" -> waitMs = now() - phaseStarted
                "act" -> actMs = now() - phaseStarted
                "verify" -> verifyMs = now() - phaseStarted
            }
            val failure = when (error) {
                is NativeActAbort -> error.code
                is ExecutionSession.Stopped -> "CANCELLED"
                is ReadAbandoned -> "CANCELLED"
                is IllegalArgumentException -> "INVALID_REQUEST"
                else -> "TARGET_NOT_STABLE"
            }
            terminalFailure = failure
            return NativeActResult(request.actionId, request.sessionId, effect, failure, targetInfo, candidates,
                NativeActTiming(resolveMs, waitMs, actMs, verifyMs), after)
        } finally {
            lastScrollFrame?.let { original ->
                // Reuse the last actual predicate frame; a terminal failure must not manufacture a new observation.
                val terminal = JSONObject(original.toString()).put("phase", "terminal").put("inputAttemptCount", scrollInputAttempts)
                    .put("inputCount", scrollInputsCompleted).put("effect", effect).put("failure", terminalFailure ?: JSONObject.NULL)
                Log.i("ViloxTiming", terminal.toString())
            }
            retained.forEach { it.close() }
        }
    }
    private fun inputFailure(completion: InputCompletion): String = when (completion.code) {
        "TIMEOUT", "CANCELLED", "VERIFY_FAILED", "APP_NOT_FOREGROUND" -> completion.code
        "EXECUTION_SESSION_STOPPING" -> "CANCELLED"
        else -> if (completion.effect == "unknown") "INJECTION_UNCONFIRMED" else "INJECTION_FAILED"
    }
    companion object {
        private fun knownBoolean(node: JSONObject, field: String): Boolean = NativeNodeFacts.value(node, field) as? Boolean
            ?: throw NativeActAbort("TARGET_FACT_UNAVAILABLE")
        private fun checked(target: ActTarget?): Boolean = target?.node?.let { knownBoolean(it, "checked") }
            ?: throw NativeActAbort("TARGET_FACT_UNAVAILABLE")
        fun bounds(node: JSONObject): TouchRect = (NativeNodeFacts.value(node, "bounds") as? JSONArray
            ?: throw NativeActAbort("TARGET_FACT_UNAVAILABLE")).let { TouchRect(it.getInt(0), it.getInt(1), it.getInt(2), it.getInt(3)) }
        private fun clipped(frame: ActFrame, selected: JSONObject): TouchRect? {
            fun visit(tree: JSONArray, parents: List<JSONObject>): List<JSONObject>? {
                for (index in 0 until tree.length()) {
                    val node = tree.getJSONObject(index)
                    val path = parents + node
                    if (node.getString("nodeId") == selected.getString("nodeId")) return path
                    visit(node.getJSONArray("children"), path)?.let { return it }
                }
                return null
            }
            val path = visit(frame.nodes, emptyList()) ?: throw NativeActAbort("TARGET_FACT_UNAVAILABLE")
            var box = TouchRect(0, 0, frame.width, frame.height)
            for (node in path) box = box.intersect(bounds(node)) ?: return null
            return box
        }
        fun flatten(tree: JSONArray): List<JSONObject> = buildList {
            for (i in 0 until tree.length()) { val node = tree.getJSONObject(i); add(node); addAll(flatten(node.getJSONArray("children"))) }
        }
        private fun diff(before: JSONArray, after: JSONArray, current: () -> Unit): List<NativeActDiffEntry> {
            val old = flatten(before).associateBy { it.getString("nodeId") }
            val fresh = flatten(after).associateBy { it.getString("nodeId") }
            return (old.keys + fresh.keys).mapNotNull { key ->
                current()
                val a = old[key]; val b = fresh[key]
                val change = when { a == null -> "added"; b == null -> "removed"; a.toString() != b.toString() -> "changed"; else -> return@mapNotNull null }
                val node = b ?: a!!
                NativeActDiffEntry(change, key, NativeNodeFacts.value(node, "class") as? String,
                    NativeNodeFacts.value(node, "id") as? String, NativeNodeFacts.value(node, "text") as? String, bounds(node).toArray().map(Int::toLong))
            }
        }
    }
}
