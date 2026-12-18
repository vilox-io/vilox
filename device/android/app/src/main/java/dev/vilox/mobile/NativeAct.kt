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
    val captureSeq: String, val invalidatedReads: Long = 0, val rotation: Int? = null,
) : java.io.Closeable { override fun close() = closeFrame() }
internal data class ActScreenshot(val screenshot: String, val captureSeq: String, val app: String)
internal data class ActTarget(val frame: ActFrame, val node: JSONObject?, val point: Pair<Float, Float>?, val bounds: TouchRect?,
                              val allowDescendantHit: Boolean = false, val textInput: Boolean = false) {
    val ref: String? get() = node?.getString("nodeId")
    fun info() = bounds?.let { NativeActTargetInfo(it.toArray().map(Int::toLong), if (node == null) 0 else 1,
        ref, point?.let { listOf(it.first.toDouble(), it.second.toDouble()) }) }
}
internal interface ActDriver {
    fun sample(pointer: Boolean, deadline: Long, current: () -> Unit): ActFrame
    fun check(target: ActTarget, current: () -> Unit)
    fun input(action: NativeActAction, target: ActTarget?, destination: ActTarget?, current: () -> Unit): InputCompletion
    fun value(target: ActTarget, current: () -> Unit): Pair<String, Boolean>?
    fun generation(): Long
    fun awaitChange(generation: Long, deadline: Long, current: () -> Unit)
    fun screenshot(current: () -> Unit): ActScreenshot
}

internal fun validateTargetIdentity(
    id: String?,
    className: String?,
    enabled: Boolean?,
    editable: Boolean?,
    identity: NativeActTargetIdentity,
) {
    if (id == null || className == null || enabled == null || editable == null) {
        throw NativeActAbort("TARGET_FACT_UNAVAILABLE")
    }
    if (id != identity.id || className != identity.`class` ||
        enabled != identity.enabled || editable != identity.editable) {
        throw NativeActAbort("NATIVE_ACT_TARGET_MISMATCH")
    }
}

internal fun validateTargetIdentity(node: JSONObject, identity: NativeActTargetIdentity) {
    if (NativeNodeFacts.unavailable(node, listOf("id", "class", "enabled", "editable"))) {
        throw NativeActAbort("TARGET_FACT_UNAVAILABLE")
    }
    validateTargetIdentity(
        id = NativeNodeFacts.value(node, "id") as? String,
        className = NativeNodeFacts.value(node, "class") as? String,
        enabled = NativeNodeFacts.value(node, "enabled") as? Boolean,
        editable = NativeNodeFacts.value(node, "editable") as? Boolean,
        identity = identity,
    )
}

/** One deadline and one owned input path. Only observation is retried. */
internal class NativeAct(private val driver: ActDriver, private val now: () -> Long = SystemClock::uptimeMillis) {
    // A pair of adjacent frames can share integer bounds while a target is
    // still moving. This 100ms actionability policy checks observed local
    // stability; it cannot predict a later animation. Unrelated animations
    // must not delay this target's admission or extend the action deadline.
    private val targetStabilityWindowMs = 100L
    private data class Ready(val frame: ActFrame, val target: ActTarget?, val destination: ActTarget? = null)
    private data class ScrollMatch(val target: ActTarget, val regionBounds: TouchRect?)
    private data class ScrollVisibility(val frame: ActFrame, val visible: Boolean)
    private data class SelectionTrace(val frame: ActFrame, val matchCount: Int, val nodeRef: String?)
    private data class ScrollFact(val identity: Any, val bounds: TouchRect, val values: List<String?>)
    private data class ScrollObservation(val region: ActTarget, val facts: Set<ScrollFact>, val completedInputs: Long)
    fun run(requested: NativeActRequest, current: () -> Unit, requestDeadline: Long? = null): NativeActResult {
        // Schema defaults describe semantic input durations; JSON validation
        // does not populate omitted fields. Normalize once before the driver.
        val request = requested.copy(action = when (requested.action.kind) {
            "longPress" -> requested.action.copy(durationMs = requested.action.durationMs ?: 1500)
            "pinch" -> requested.action.copy(durationMs = requested.action.durationMs ?: 400)
            else -> requested.action
        })
        val start = now()
        val deadline = requestDeadline ?: if (request.timeoutMs > Long.MAX_VALUE - start) Long.MAX_VALUE else start + request.timeoutMs
        var resolveMs = 0L; var waitMs = 0L; var actMs = 0L; var verifyMs = 0L
        var effect = "not_applied"
        var targetInfo: NativeActTargetInfo? = null
        var candidates: List<NativeActCandidate>? = null
        var after: NativeActAfter? = null
        var before: JSONArray? = null
        var chosen: ActTarget? = null
        var replacedValue: String? = null
        var destination: ActTarget? = null
        var scrollInputAttempts = 0L
        var scrollInputsCompleted = 0L
        var lastScrollFrame: JSONObject? = null
        var coveredScrollTarget: TouchRect? = null
        var scrollBaseline: ScrollObservation? = null
        var noNewObservationRounds = 0
        var terminalFailure: String? = null
        var lastCheckedVerification: JSONObject? = null
        var firstSample: ActFrame? = null
        var lastSample: ActFrame? = null
        var firstSampleAt: Long? = null
        var lastSampleAt: Long? = null
        var firstSelection: SelectionTrace? = null
        var lastSelection: SelectionTrace? = null
        var sampleCount = 0L
        var lastReadiness: JSONObject? = null
        val readinessDecisions = linkedMapOf<String, Long>()
        val retained = mutableListOf<ActFrame>()
        var readinessBaseline: Ready? = null
        var scrollVisibilityBaseline: ActTarget? = null
        var invalidatedReads = 0L
        var foregroundMisses = 0L
        var foregroundWaitMs = 0L
        var foregroundResolveWaitMs = 0L
        var phase = "resolve"
        var phaseStarted = start
        var failureBoundaryObserved = false
        var failureOrigin: String? = null
        var exceptionType: String? = null
        var preflightCode: String? = null
        var lastInput: NativeActInputDiagnostics? = null
        fun recordFailure(origin: String, error: Exception) {
            failureBoundaryObserved = true
            failureOrigin = origin
            exceptionType = nativeDiagnosticExceptionType(error)
            preflightCode = (error as? NativePreflight.Rejected)?.code?.name
        }
        fun recordInput(completion: InputCompletion, origin: String) {
            completion.diagnostics?.let { lastInput = it }
            if (completion.status != "completed") {
                failureBoundaryObserved = true
                failureOrigin = if (completion.failureOrigin == InputFailureOrigin.DOWN_GUARD) origin + "_down_guard" else origin
                exceptionType = completion.exceptionType
                preflightCode = completion.preflightCode
            }
        }
        // Retrying is safe only with positive evidence that no contact was
        // dispatched. A missing or partial diagnostic record cannot prove the
        // swipe was not applied, so it must retain its terminal failure.
        fun inputNotDispatched(completion: InputCompletion): Boolean {
            if (completion.status == "completed" || completion.effect != "not_applied" || completion.partial) return false
            val diagnostics = completion.diagnostics ?: return false
            return diagnostics.mutationsStarted == 0L && diagnostics.acceptedEvents == 0L &&
                diagnostics.completedTouchContacts == 0L && !diagnostics.contactOpen && !diagnostics.keysOpen &&
                diagnostics.cleanupConfirmed && diagnostics.effect == "not_applied"
        }
        fun diagnostics() = NativeActDiagnostics(phase = phase, failureOrigin = failureOrigin,
            exceptionType = exceptionType, preflightCode = preflightCode,
            scrollInputAttempts = scrollInputAttempts, scrollInputsCompleted = scrollInputsCompleted,
            lastInput = lastInput)
        fun check() {
            // The action's own deadline wins over a concurrent stop/abandon:
            // expiring before input is dispatched is TIMEOUT, not a cancellation.
            if (now() >= deadline) throw NativeActAbort("TIMEOUT")
            try { current() } catch (_: ExecutionSession.Stopped) { throw NativeActAbort("CANCELLED") }
                catch (_: ReadAbandoned) { throw NativeActAbort("CANCELLED") }
        }
        fun sample(pointer: Boolean, waitForForeground: Boolean = false): ActFrame {
            var foregroundWaitingAt: Long? = null
            try { while (true) {
                check()
                val frame = driver.sample(pointer, deadline, ::check)
                sampleCount++
                val sampledAt = now()
                if (firstSample == null) { firstSample = frame; firstSampleAt = sampledAt }
                lastSample = frame
                lastSampleAt = sampledAt
                invalidatedReads += frame.invalidatedReads
                retained.add(frame)
                // Keep the two compared samples and the original live handle
                // used for readback, rather than every observation until timeout.
                retained.toList().dropLast(2).forEach { old ->
                    if (old !== chosen?.frame && old !== destination?.frame && old !== scrollBaseline?.region?.frame &&
                        old !== readinessBaseline?.frame && old !== scrollVisibilityBaseline?.frame) { retained.remove(old); old.close() }
                }
                if (frame.app == request.app) return frame
                if (!waitForForeground) throw NativeActAbort("APP_NOT_FOREGROUND")
                // Launch acceptance does not imply foreground readiness. Only
                // reobserve here: foreign trees never reach selector/predicate
                // evaluation, and this wait cannot enclose an input attempt.
                if (foregroundWaitingAt == null) foregroundWaitingAt = now()
                foregroundMisses++
                readinessBaseline = null
                scrollBaseline = null; noNewObservationRounds = 0
                readinessDecisions["app_not_foreground"] = (readinessDecisions["app_not_foreground"] ?: 0L) + 1L
                lastReadiness = JSONObject().put("reason", "app_not_foreground").put("captureSeq", frame.captureSeq)
                    .put("app", frame.app).put("windowId", frame.windowId).put("generation", frame.generation)
                driver.awaitChange(frame.generation, deadline, ::check)
            } } finally {
                foregroundWaitingAt?.let {
                    val elapsed = now() - it
                    foregroundWaitMs += elapsed
                    if (phase == "resolve") foregroundResolveWaitMs += elapsed
                }
            }
        }
        // Foreground admission can begin during the first resolving sample;
        // report that interval as waiting without counting it twice.
        fun timing() = NativeActTiming(resolveMs - foregroundResolveWaitMs, waitMs + foregroundResolveWaitMs, actMs, verifyMs)
        fun select(frame: ActFrame, selector: JSONObject) = try { NativeSelector(frame.nodes, ::check).resolve(selector) }
            catch (error: IllegalArgumentException) { throw NativeActAbort(if (error.message == "selector facts unavailable") "TARGET_FACT_UNAVAILABLE" else "INVALID_REQUEST") }
        fun implicitScrollRegion(frame: ActFrame): List<JSONObject> {
            fun outermost(tree: JSONArray): List<JSONObject> = buildList {
                for (index in 0 until tree.length()) {
                    check()
                    val node = tree.getJSONObject(index)
                    if (knownBoolean(node, "scrollable")) add(node)
                    else addAll(outermost(node.getJSONArray("children")))
                }
            }
            fun enclosing(node: JSONObject): List<JSONObject> {
                for (parent in nodePath(frame, node).dropLast(1).asReversed()) {
                    check()
                    if (knownBoolean(parent, "scrollable")) return listOf(parent)
                }
                return emptyList()
            }
            val until = JSONObject(requireNotNull(request.action.until).toString())
            if (until.optString("kind") == "descendant") {
                // An authored scope remains authoritative when virtualized
                // content has not materialized, or has several enclosing views.
                val anchors = select(frame, until.getJSONObject("ancestor"))
                if (anchors.size != 1) return anchors
                val anchor = anchors.single()
                if (knownBoolean(anchor, "scrollable")) return listOf(anchor)
                val regions = outermost(anchor.getJSONArray("children"))
                return if (regions.isNotEmpty()) regions else enclosing(anchor)
            }
            val matches = select(frame, until)
            if (matches.size > 1) throw NativeActAbort("AMBIGUOUS")
            // Actual parent edges constrain a materialized target. Otherwise
            // only one outer scroll root is inferable; parallel roots retain
            // the normal ambiguity rejection rather than choosing tree order.
            return matches.singleOrNull()?.let(::enclosing) ?: outermost(frame.nodes)
        }
        fun target(frame: ActFrame, spec: NativeActTarget, pointer: Boolean, actionable: Boolean = true,
                   identity: NativeActTargetIdentity? = null): ActTarget? {
            if (spec.point != null) {
                val point = spec.point[0].toFloat() to spec.point[1].toFloat()
                val box = if (pointer) try { frame.geometry().at(spec.point[0], spec.point[1]) }
                    catch (error: NativePreflight.Rejected) { throw NativeActAbort("TARGET_FACT_UNAVAILABLE") }
                    catch (_: Exception) { throw NativeActAbort("TARGET_COVERED") }
                    else TouchRect(0, 0, frame.width, frame.height)
                return ActTarget(frame, null, point, box)
            }
            val matches = if (request.action.kind == "scrollUntil" && request.target == null)
                implicitScrollRegion(frame) else select(frame, JSONObject(requireNotNull(spec.selector).toString()))
            val selection = SelectionTrace(frame, matches.size, matches.singleOrNull()?.getString("nodeId"))
            if (firstSelection == null) firstSelection = selection
            lastSelection = selection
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
            if (identity != null) validateTargetIdentity(node, identity)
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
            val textInput = request.action.kind == "type"
            // An editor that already owns input focus can remain the text
            // destination behind the IME. Acquiring focus still needs visibility.
            val focusedEditor = textInput && knownBoolean(node, "editable") && knownBoolean(node, "focused")
            if ((!knownBoolean(node, "visible") && !focusedEditor) || !rawBounds.nonempty) return null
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
            return ActTarget(frame, node, point, box, allowDescendantHit = scrollContainer, textInput = textInput)
        }
        fun equivalent(a: ActTarget, b: ActTarget): Boolean {
            if (a.frame.width != b.frame.width || a.frame.height != b.frame.height || a.frame.rotation != b.frame.rotation || a.frame.windowId != b.frame.windowId) return false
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
            // Native selectors are admitted by equivalent target identity,
            // facts and routed geometry, followed by a live refresh/hit guard.
            // Optional window performance statistics do not prove a node hit.
            if (a.node != null && b.node != null) return true
            val before = a.frame.presentation ?: return false
            val after = b.frame.presentation ?: return false
            // A point has no native identity, so retain its window-wide guard.
            return after == before
        }
        fun readiness(reason: String, frame: ActFrame, next: ActFrame? = null,
                      first: ActTarget? = null, second: ActTarget? = null,
                      sameTarget: Boolean? = null, sameDestination: Boolean? = null) {
            readinessDecisions[reason] = (readinessDecisions[reason] ?: 0L) + 1L
            // Freeze the compared facts only. This diagnostic performs no AX
            // reads and never includes selected text or changes admission.
            lastReadiness = JSONObject().put("reason", reason).put("captureSeq", frame.captureSeq)
                .put("nextCaptureSeq", next?.captureSeq ?: JSONObject.NULL)
                .put("windowId", frame.windowId).put("nextWindowId", next?.windowId ?: JSONObject.NULL)
                .put("generation", frame.generation).put("nextGeneration", next?.generation ?: JSONObject.NULL)
                .put("presentationBeforeNs", frame.presentation ?: JSONObject.NULL)
                .put("presentationAfterNs", next?.presentation ?: JSONObject.NULL)
                .put("targetEquivalent", sameTarget ?: JSONObject.NULL)
                .put("destinationEquivalent", sameDestination ?: JSONObject.NULL)
                .put("matchCount", lastSelection?.matchCount ?: JSONObject.NULL)
                .put("targetIdentityEqual", if (first?.ref != null && second?.ref != null)
                    first.frame.identities[first.ref] == second.frame.identities[second.ref] else JSONObject.NULL)
                .put("targetChangedFields", JSONArray(if (first != null && second != null)
                    NativeNodeFacts.targetFields.filter { field ->
                        first.node?.let { NativeNodeFacts.value(it, field) }?.toString() !=
                            second.node?.let { NativeNodeFacts.value(it, field) }?.toString()
                    } else emptyList<String>()))
                .put("targetBounds", first?.bounds?.let { JSONArray(it.toArray().toList()) } ?: JSONObject.NULL)
                .put("nextTargetBounds", second?.bounds?.let { JSONArray(it.toArray().toList()) } ?: JSONObject.NULL)
                .put("targetRef", first?.ref ?: JSONObject.NULL).put("nextTargetRef", second?.ref ?: JSONObject.NULL)
        }
        fun visibleScrollTarget(frame: ActFrame): ScrollMatch? {
            val summary = JSONObject().put("event", "scroll_until_frame").put("phase", "predicate")
                .put("actionId", request.actionId).put("sessionId", request.sessionId).put("sequence", request.sequence)
                .put("captureSeq", frame.captureSeq).put("timeMs", now()).put("viewport", JSONArray(listOf(frame.width, frame.height)))
                .put("regionMatchCount", JSONObject.NULL).put("untilMatchCount", JSONObject.NULL).put("nativeVisible", JSONObject.NULL)
                .put("regionBounds", JSONObject.NULL).put("untilBounds", JSONObject.NULL)
                .put("ancestorClip", JSONObject.NULL).put("effectiveRect", JSONObject.NULL).put("clipEvaluated", false)
                // ActFrame owns routing geometry, but does not expose an IME identity or rectangle.
                .put("keyboardKnown", false).put("keyboardVisible", JSONObject.NULL).put("keyboardRects", JSONObject.NULL)
                .put("inputAttemptCount", scrollInputAttempts).put("inputCount", scrollInputsCompleted)
                .put("inputCountBasis", "completed_swipe_calls").put("decision", "error")
            lastScrollFrame = summary
            coveredScrollTarget = null
            try {
                val until = JSONObject(requireNotNull(request.action.until).toString())
                val selector = request.target?.selector?.let { ancestor ->
                    JSONObject().put("kind", "descendant").put("ancestor", JSONObject(ancestor.toString())).put("locator", until)
                } ?: until
                val regionBounds = request.target?.let { region ->
                    val regions = select(frame, JSONObject((region.selector ?: throw NativeActAbort("TARGET_REQUIRED")).toString()))
                    summary.put("regionMatchCount", regions.size)
                    if (regions.size > 1) throw NativeActAbort("AMBIGUOUS")
                    if (regions.isEmpty()) { summary.put("decision", "continue"); return null }
                    summary.put("regionBounds", NativeNodeFacts.value(regions.single(), "bounds") ?: JSONObject.NULL)
                    clipped(frame, regions.single())
                }
                val found = select(frame, selector)
                summary.put("untilMatchCount", found.size)
                if (found.size > 1) throw NativeActAbort("AMBIGUOUS")
                val node = found.singleOrNull() ?: run { summary.put("decision", "continue"); return null }
                summary.put("untilBounds", NativeNodeFacts.value(node, "bounds") ?: JSONObject.NULL)
                val visible = knownBoolean(node, "visible")
                summary.put("nativeVisible", visible)
                if (!visible) { summary.put("decision", "continue"); return null }
                summary.put("clipEvaluated", true)
                val box = clipped(frame, node) ?: run { summary.put("decision", "continue"); return null }
                summary.put("ancestorClip", JSONArray(box.toArray().toList()))
                val geometry = try { frame.geometry() }
                    catch (_: NativePreflight.Rejected) { throw NativeActAbort("TARGET_FACT_UNAVAILABLE") }
                return try {
                    val reachable = geometry.target(box)
                    summary.put("effectiveRect", JSONArray(reachable.toArray().toList())).put("decision", "satisfied")
                    ScrollMatch(ActTarget(frame, node, null, reachable), regionBounds)
                } catch (_: IllegalArgumentException) {
                    coveredScrollTarget = box
                    summary.put("decision", "covered")
                    null
                }
            } finally { Log.i("ViloxTiming", summary.toString()) }
        }
        // ready() and the search loop can consume the same completed quiet
        // window. Any new observation has a distinct capture sequence.
        var confirmedScrollFrame: ActFrame? = null
        fun scrollVisibility(initial: ActFrame, waitForForeground: Boolean = false): ScrollVisibility {
            if (initial === confirmedScrollFrame) return ScrollVisibility(initial, true)
            val first = visibleScrollTarget(initial) ?: return ScrollVisibility(initial, false)
            // Every caller shares this terminal appearance claim. A positive
            // answer decides that no more input is needed, so it must observe
            // the target itself in one quiet pair: a single frame can race the
            // content transition the scroll just triggered (a node can appear
            // in the tree before layout publishes its final position) and
            // hand a transient fact to the next step. Negative answers only
            // decide that another swipe is owed; they stay single-frame.
            var baseline = first
            var stableSince = now()
            scrollVisibilityBaseline = baseline.target
            try {
                while (true) {
                    // A frame before an IME/layout transition cannot complete
                    // a scroll. Compare its destination under the same local
                    // stability policy used for pointer admission.
                    val foregroundMissesBeforeSample = foregroundMisses
                    val nextFrame = sample(true, waitForForeground)
                    val next = visibleScrollTarget(nextFrame) ?: return ScrollVisibility(nextFrame, false)
                    // The IME can resize the viewport before the destination itself moves.
                    if (foregroundMisses != foregroundMissesBeforeSample || baseline.regionBounds != next.regionBounds ||
                        !equivalent(baseline.target, next.target)) {
                        baseline = next
                        scrollVisibilityBaseline = baseline.target
                        stableSince = now()
                    }
                    if (now() - stableSince >= targetStabilityWindowMs) {
                        confirmedScrollFrame = nextFrame
                        return ScrollVisibility(nextFrame, true)
                    }
                }
            } finally { scrollVisibilityBaseline = null }
        }
        fun scrollObservation(region: ActTarget): ScrollObservation? {
            // A point/window gesture has no declared native region identity.
            // Keep its existing input path, without inventing progress proof.
            val node = region.node ?: return null
            val clip = region.bounds ?: throw NativeActAbort("TARGET_FACT_UNAVAILABLE")
            val facts = mutableSetOf<ScrollFact>()
            fun visit(node: JSONObject, ancestorClip: TouchRect) {
                check()
                if (!knownBoolean(node, "visible")) return
                val visibleBounds = ancestorClip.intersect(bounds(node)) ?: return
                val identity = region.frame.identities[node.getString("nodeId")]
                    ?: throw NativeActAbort("TARGET_FACT_UNAVAILABLE")
                // Native identity alone can be reused by a virtualized row.
                // Freeze its already captured public semantics as well; no
                // capture-local path, extra AX read or entered value is logged.
                val values = NativeNodeFacts.targetFields.filter { it != "bounds" }.map { NativeNodeFacts.value(node, it)?.toString() }
                facts.add(ScrollFact(identity, visibleBounds, values))
                val children = node.getJSONArray("children")
                for (index in 0 until children.length()) visit(children.getJSONObject(index), visibleBounds)
            }
            visit(node, clip)
            return ScrollObservation(region, facts, scrollInputsCompleted)
        }
        fun ready(initial: ActFrame, spec: NativeActTarget, pointer: Boolean,
                  to: NativeActTarget? = null, waitForForeground: Boolean = false, stabilize: Boolean = true,
                  identity: NativeActTargetIdentity? = null, onUnready: () -> Unit = {}): Ready {
            var frame = initial
            var stableSince: Long? = null
            // The admission comparison below pairs adjacent samples. When the
            // quiet interval elapses between two comparisons, the evidence is
            // still one pair short: resampling immediately at the window's end
            // observes the same unchanged target the next checkpoint would,
            // without lending the target up to another full checkpoint period
            // to start moving again.
            var confirmAtMs: Long? = null
            // scrollUntil's container is only the swipe carrier, never the
            // click target: it needs reachability, not the quiet interval.
            // Stability is reserved for the final click admission.
            val requiredStabilityMs = if (stabilize && pointer && spec.selector != null) targetStabilityWindowMs else 0L
            fun resetStability() { readinessBaseline = null; stableSince = null; confirmAtMs = null }
            try { while (true) {
                check()
                if (request.action.kind == "scrollUntil") {
                    val visibility = scrollVisibility(frame, waitForForeground)
                    frame = visibility.frame
                    if (visibility.visible) return Ready(frame, null)
                }
                val first = target(frame, spec, pointer, identity = identity)
                if (first != null) {
                    if (request.action.kind == "setChecked" && checked(first) == request.action.checked) return Ready(frame, first)
                    val oldDestination = to?.let { target(frame, it, pointer) }
                    if (requiredStabilityMs > 0) {
                        val baseline = readinessBaseline
                        val sameBaseline = baseline != null && baseline.target != null && equivalent(baseline.target, first) &&
                            (to == null || baseline.destination != null && oldDestination != null &&
                                equivalent(baseline.destination, oldDestination))
                        if (!sameBaseline) {
                            // Retain this real frame until the quiet interval
                            // ends; recycled AX handles cannot prove identity.
                            readinessBaseline = Ready(frame, first, oldDestination)
                            stableSince = now()
                            confirmAtMs = null
                        }
                    }
                    // Both samples synchronize the input surface, clear AX
                    // caches and compare the selected native target itself.
                    val invalidationsBeforeSample = invalidatedReads
                    val foregroundMissesBeforeSample = foregroundMisses
                    readiness("awaiting_second_sample", frame, first = first)
                    var nextFrame = sample(pointer, waitForForeground)
                    if (request.action.kind == "scrollUntil") {
                        val visibility = scrollVisibility(nextFrame, waitForForeground)
                        nextFrame = visibility.frame
                        if (visibility.visible) return Ready(nextFrame, null)
                    }
                    if (foregroundMisses != foregroundMissesBeforeSample) {
                        // Even an identical returned node needs a fresh pair
                        // and stability interval after foreground ownership broke.
                        onUnready(); resetStability()
                        frame = nextFrame
                        continue
                    }
                    val next = target(nextFrame, spec, pointer, identity = identity)
                    if (next != null && request.action.kind == "setChecked" && checked(next) == request.action.checked) return Ready(nextFrame, next)
                    val newDestination = to?.let { target(nextFrame, it, pointer) }
                    val sameDestination = to == null || oldDestination != null && newDestination != null && equivalent(oldDestination, newDestination)
                    val sameTarget = next != null && equivalent(first, next)
                    if (request.action.kind == "scrollUntil" && !sameTarget) {
                        scrollBaseline = null; noNewObservationRounds = 0
                    }
                    val admitted = sameTarget && sameDestination && (!pointer ||
                        presented(first, next!!) && (to == null || presented(oldDestination!!, newDestination!!)))
                    val stableForMs = stableSince?.let { now() - it } ?: 0L
                    val locallyStable = requiredStabilityMs == 0L || stableForMs >= requiredStabilityMs
                    val reason = when {
                        next == null -> "next_target_unavailable"
                        !sameTarget -> "target_changed"
                        !sameDestination -> "destination_changed"
                        admitted && !locallyStable -> "target_stabilizing"
                        admitted -> "admitted"
                        first.frame.presentation == null || next.frame.presentation == null -> "presentation_missing"
                        next.frame.presentation < first.frame.presentation -> "presentation_regressed"
                        !presented(first, next) -> "point_presentation_changed"
                        else -> "destination_presentation_changed"
                    }
                    readiness(reason, frame, nextFrame, first, next, sameTarget, sameDestination)
                    lastReadiness?.put("stabilityWindowMs", requiredStabilityMs)?.put("stableForMs", stableForMs)
                    if (admitted && locallyStable)
                        return Ready(nextFrame, next, newDestination)
                    if (admitted && !locallyStable && stableSince != null && requiredStabilityMs > 0)
                        confirmAtMs = stableSince!! + requiredStabilityMs
                    else if (!admitted)
                        confirmAtMs = null
                    onUnready()
                    if (!admitted) resetStability()
                    frame = nextFrame
                    // A target changed across an invalidated read. Its event
                    // already happened: rebuild the pair without waiting for
                    // another event. Equal live target facts need no such wait.
                    if (invalidatedReads != invalidationsBeforeSample) continue
                } else {
                    onUnready()
                    resetStability()
                    if (request.action.kind == "scrollUntil") { scrollBaseline = null; noNewObservationRounds = 0 }
                    readiness("target_unavailable", frame)
                }
                val confirm = confirmAtMs
                if (confirm != null && now() >= confirm) {
                    // The quiet interval has already elapsed between comparison
                    // pairs; the confirming sample is owed now, not after one
                    // more checkpoint.
                    frame = sample(pointer, waitForForeground)
                    continue
                }
                if (confirm != null) {
                    val remaining = confirm - now()
                    if (remaining <= 50) {
                        SystemClock.sleep(remaining)
                        frame = sample(pointer, waitForForeground)
                        continue
                    }
                }
                driver.awaitChange(frame.generation, deadline, ::check)
                frame = sample(pointer, waitForForeground)
            } } finally { readinessBaseline = null }
        }
        fun admit(initial: ActFrame, spec: NativeActTarget, pointer: Boolean,
                  to: NativeActTarget? = null, stabilize: Boolean = true,
                  identity: NativeActTargetIdentity? = null): Ready {
            var frame = initial
            var resample = false
            var lastRejection: String? = null
            while (true) {
                var resolved: Ready? = null
                val foregroundMissesBeforeAdmission = foregroundMisses
                try {
                    if (resample) frame = sample(pointer, waitForForeground = true)
                    // A later observation of a different readiness failure
                    // supersedes the previous explicit coverage rejection.
                    resolved = ready(frame, spec, pointer, to, waitForForeground = true, stabilize,
                        identity = identity) { lastRejection = null }
                    resolved.target?.let {
                        if (request.action.kind != "setChecked" || checked(it) != request.action.checked)
                            driver.check(it, ::check)
                    }
                    resolved.destination?.let { driver.check(it, ::check) }
                    return resolved
                } catch (error: Exception) {
                    val preflight = (error as? NativePreflight.Rejected)?.code
                    val code = (error as? NativeActAbort)?.code ?: throw error
                    if (foregroundMisses != foregroundMissesBeforeAdmission) lastRejection = null
                    if (code == "TIMEOUT" && lastRejection == "TARGET_COVERED")
                        throw NativeActAbort("TARGET_COVERED")
                    // Selector geometry or its live hit check can be covered
                    // during entry animation. Reobserve inside this action's
                    // original budget; explicit points retain immediate rejection.
                    // This boundary never encloses InputSequence or replays input.
                    val covered = pointer && spec.selector != null && (to == null || to.selector != null) &&
                        code == "TARGET_COVERED"
                    // An admitted target can read as not visible while the IME window is shown
                    // and the WebView relayouts its visible area. Reobserve it inside the
                    // same deadline; a target that disappeared for good exhausts the wait.
                    val changedAtLiveGuard = resolved != null &&
                        (code == "TARGET_NOT_STABLE" || code == "TARGET_NOT_VISIBLE")
                    if (!changedAtLiveGuard && !covered) throw error
                    lastRejection = code
                    if (request.action.kind == "scrollUntil") { scrollBaseline = null; noNewObservationRounds = 0 }
                    val observed = resolved?.frame ?: lastSample ?: frame
                    readiness(if (covered) "target_covered" else "live_guard_changed", observed, first = resolved?.target)
                    Log.i("ViloxTiming", JSONObject().put("event", "act_preinput_changed")
                        .put("actionId", request.actionId).put("sessionId", request.sessionId)
                        .put("phase", phase).put("reason", code)
                        .put("preflightCode", preflight?.name ?: JSONObject.NULL)
                        .put("captureSeq", observed.captureSeq).toString())
                    if (covered) try {
                        driver.awaitChange(observed.generation, deadline, ::check)
                    } catch (expired: NativeActAbort) {
                        if (expired.code == "TIMEOUT") throw NativeActAbort("TARGET_COVERED")
                        throw expired
                    }
                    // Neither earlier sample can seed a fresh pair after the
                    // live guard observed newer facts. Keep the original deadline.
                    resample = true
                }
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
            // A zero-swipe result still claims that the target is reachable.
            // Synchronize the input surface before testing it, including IME
            // relayout caused by the preceding text input; no input is sent.
            var frame = sample(pointer && kind != "setChecked", waitForForeground = true)
            // Capture JSON is frozen before this frame is returned. Native
            // handle refresh/release cannot mutate its exported values.
            if (request.capture == "afterTreeDiff") before = frame.nodes
            if (kind == "setChecked") {
                val currentTarget = target(frame, request.target!!, false, identity = request.targetIdentity)
                pointer = currentTarget == null || checked(currentTarget) != request.action.checked
                if (pointer) frame = sample(true, waitForForeground = true)
            } else if (kind == "scrollUntil") {
                val visibility = scrollVisibility(frame, waitForForeground = true)
                frame = visibility.frame
                scrollNeedsInput = !visibility.visible && request.action.maxSwipes != 0L
                pointer = scrollNeedsInput
                if (scrollNeedsInput) {
                    // target() resolves the implicit region from the authored
                    // scope and real hierarchy afresh in each sampled frame.
                    if (inputTarget == null) inputTarget = NativeActTarget(selector = kotlinx.serialization.json.Json.parseToJsonElement("""{"scrollable":true}"""))
                    frame = sample(true, waitForForeground = true)
                }
            }
            // Resolve selector facts first. Pointer reachability belongs to
            // admission, where a transiently covered target can be reobserved.
            if (kind != "scrollUntil") inputTarget?.let {
                target(frame, it, false, identity = if (it === request.target) request.targetIdentity else null)
            }
            resolveMs = now() - resolving
            val waiting = now()
            phase = "wait"; phaseStarted = waiting
            if ((kind != "key" || inputTarget != null) && (kind != "scrollUntil" || scrollNeedsInput)) {
                val resolved = admit(frame, inputTarget!!, pointer, if (kind == "drag" || kind == "swipe") request.action.to else null,
                    stabilize = kind != "scrollUntil",
                    identity = if (inputTarget === request.target) request.targetIdentity else null)
                frame = resolved.frame; chosen = resolved.target; destination = resolved.destination
                targetInfo = chosen?.info()
            }
            waitMs = now() - waiting
            check()
            val acting = now()
            phase = "act"; phaseStarted = acting
            try {
                if (kind == "type" && request.action.mode == "replace") {
                    // A replace completes once the editor no longer reads back its previous value; the App may transform the new value.
                    val current = chosen?.let { driver.value(it, ::check) }
                    if (current != null && !current.second && current.first != request.action.text!!) {
                        replacedValue = current.first
                    }
                }
                if (kind == "scrollUntil") {
                    var swipes = 0L
                    var searchFrame = frame
                    var pendingScrollFailure: NativeActAbort? = null
                    var recordPendingScrollFailure: (() -> Unit)? = null
                    fun notePendingScrollFailure(error: NativeActAbort, record: () -> Unit) {
                        if (pendingScrollFailure == null) {
                            pendingScrollFailure = error
                            recordPendingScrollFailure = record
                        }
                    }
                    fun failAfterDeadline(fallback: NativeActAbort): Nothing {
                        val pending = pendingScrollFailure
                        if (pending != null) {
                            recordPendingScrollFailure?.invoke()
                            throw pending
                        }
                        throw fallback
                    }
                    fun failPendingOnTimeout(error: NativeActAbort): Nothing {
                        if (error.code == "TIMEOUT" && pendingScrollFailure != null) failAfterDeadline(error)
                        throw error
                    }
                    fun carrierIdentity(target: ActTarget): Any {
                        val ref = target.ref ?: throw NativeActAbort("TARGET_FACT_UNAVAILABLE")
                        return target.frame.identities[ref] ?: throw NativeActAbort("TARGET_FACT_UNAVAILABLE")
                    }
                    fun movesAway(target: ActTarget): Boolean {
                        val covered = coveredScrollTarget ?: return false
                        val region = requireNotNull(target.bounds)
                        return when (request.action.direction) {
                            "up" -> covered.bottom <= region.top
                            "down" -> covered.top >= region.bottom
                            "left" -> covered.right <= region.left
                            "right" -> covered.left >= region.right
                            else -> false
                        }
                    }
                    while (true) {
                        try { check() } catch (error: NativeActAbort) { failPendingOnTimeout(error) }
                        val visibility = try { scrollVisibility(searchFrame) } catch (error: NativeActAbort) { failPendingOnTimeout(error) }
                        searchFrame = visibility.frame
                        if (visibility.visible) break
                        if (request.action.maxSwipes != null && swipes >= request.action.maxSwipes) throw NativeActAbort("SCROLL_EXHAUSTED")
                        if (chosen?.frame !== searchFrame || chosen?.point == null) {
                            // A completed swipe changes scroll content, not
                            // necessarily its selected container. The previous
                            // admitted container and the synchronized post-swipe
                            // sample already form a pair: resolve it again and
                            // compare the same identity, facts, geometry and
                            // completed presentation used by ready(). A changed
                            // container still needs a new readiness pair.
                            val previous = chosen
                            val next = if (previous?.point != null) target(searchFrame, inputTarget!!, true,
                                identity = if (inputTarget === request.target) request.targetIdentity else null) else null
                            val resolved = if (previous != null && next != null && equivalent(previous, next) && presented(previous, next))
                                Ready(searchFrame, next) else ready(searchFrame, inputTarget!!, true, waitForForeground = false,
                                    stabilize = false, identity = if (inputTarget === request.target) request.targetIdentity else null)
                            chosen = resolved.target; searchFrame = resolved.frame
                            targetInfo = chosen?.info()
                            continue
                        }
                        // The destination is already in the viewport. A swipe away from
                        // the reachable region would discard it, so wait for the cover
                        // to change. A swipe toward the region (e.g. above an IME) is valid.
                        if (movesAway(chosen!!)) {
                            readiness("target_covered", searchFrame, first = chosen)
                            try {
                                driver.awaitChange(searchFrame.generation, deadline, ::check)
                                searchFrame = sample(true)
                            } catch (error: NativeActAbort) {
                                if (error.code == "TIMEOUT") {
                                    if (pendingScrollFailure != null) failAfterDeadline(error)
                                    throw NativeActAbort("TARGET_COVERED")
                                }
                                throw error
                            }
                            continue
                        }
                        val observed = scrollObservation(chosen!!)
                        val previousObservation = scrollBaseline
                        val comparable = observed != null && previousObservation != null &&
                            observed.completedInputs == previousObservation.completedInputs + 1 &&
                            previousObservation.region.frame.captureSeq != searchFrame.captureSeq &&
                            previousObservation.region.frame.app == searchFrame.app &&
                            equivalent(previousObservation.region, observed.region)
                        val newFacts = observed?.let { observation ->
                            if (comparable) observation.facts.count { it !in previousObservation!!.facts } else observation.facts.size
                        }
                        noNewObservationRounds = if (comparable && newFacts == 0) noNewObservationRounds + 1 else 0
                        // These handles belong to the retained frame. Replace
                        // the bounded baseline each round and keep it alive
                        // until comparison; recycled AX handles are not IDs.
                        scrollBaseline = observed
                        lastScrollFrame?.put("noNewObservationRounds", noNewObservationRounds)
                            ?.put("scopedFactCount", observed?.facts?.size ?: JSONObject.NULL)
                            ?.put("newScopedFactCount", newFacts ?: JSONObject.NULL)
                        // Two motionless swipes end input. An asynchronous result can still
                        // appear in the current viewport without another gesture or AX event.
                        if (noNewObservationRounds >= 2) {
                            try {
                                while (true) {
                                    driver.awaitChange(searchFrame.generation, deadline, ::check)
                                    val settled = scrollVisibility(sample(true))
                                    searchFrame = settled.frame
                                    if (settled.visible) break
                                }
                            } catch (error: NativeActAbort) {
                                if (error.code == "TIMEOUT") {
                                    if (pendingScrollFailure != null) failAfterDeadline(error)
                                    throw NativeActAbort("SCROLL_NO_PROGRESS")
                                }
                                throw error
                            }
                            break
                        }
                        val cycleStarted = SystemClock.elapsedRealtimeNanos()
                        var inputCapture = searchFrame.captureSeq
                        var checkNs: Long? = null; var inputNs: Long? = null; var sampleNs: Long? = null
                        var inputStatus: String? = null
                        var nextCapture: String? = null
                        var stageStarted = cycleStarted
                        // The scrollUntil live guard can observe the carrier itself moving
                        // (for example while a cold-start splash window exits) before the
                        // swipe injected any contact. Re-sample and re-admit that selector
                        // inside the original deadline, without sleeping or replaying a
                        // swipe that may have dispatched.
                        fun recoverScrollCarrier(expected: ActTarget): Ready {
                            val identity = if (inputTarget === request.target) request.targetIdentity else null
                            val expectedIdentity = carrierIdentity(expected)
                            try {
                                val observed = sample(true, waitForForeground = true)
                                val resolved = ready(observed, inputTarget!!, true, waitForForeground = true,
                                    stabilize = false, identity = identity)
                                resolved.target?.let { recovered ->
                                    if (carrierIdentity(recovered) != expectedIdentity) {
                                        throw NativeActAbort("NATIVE_ACT_TARGET_MISMATCH")
                                    }
                                    // Compare the retried swipe with the carrier immediately
                                    // before it. Refresh that baseline after recovery so the
                                    // movement that forced the retry neither resets a
                                    // motionless-swipe streak nor passes as scroll progress.
                                    val previous = scrollBaseline?.region
                                    val recoveredRef = recovered.ref
                                    val sameCarrier = previous != null && recoveredRef != null &&
                                        previous.ref == recoveredRef &&
                                        previous.frame.identities[recoveredRef] == recovered.frame.identities[recoveredRef]
                                    if (previous != null && !sameCarrier) noNewObservationRounds = 0
                                    scrollBaseline = scrollObservation(recovered)
                                }
                                return resolved
                            } catch (error: NativeActAbort) {
                                if (error.code == "TIMEOUT" && pendingScrollFailure != null) failAfterDeadline(error)
                                throw error
                            } catch (error: CaptureUnavailable) {
                                if (pendingScrollFailure != null) failAfterDeadline(NativeActAbort("TIMEOUT"))
                                throw error
                            }
                        }
                        fun retryUnsentSwipe(origin: String, error: NativeActAbort, record: () -> Unit): Boolean {
                            notePendingScrollFailure(error, record)
                            readiness("live_guard_changed", searchFrame, first = chosen)
                            Log.i("ViloxTiming", JSONObject().put("event", "act_preinput_changed")
                                .put("actionId", request.actionId).put("sessionId", request.sessionId)
                                .put("phase", phase).put("reason", error.code).put("origin", origin)
                                .put("captureSeq", searchFrame.captureSeq).toString())
                            val expected = chosen ?: throw NativeActAbort("TARGET_FACT_UNAVAILABLE")
                            val resolved = recoverScrollCarrier(expected)
                            chosen = resolved.target; searchFrame = resolved.frame
                            targetInfo = chosen?.info(); inputCapture = searchFrame.captureSeq
                            return chosen != null && !movesAway(chosen!!)
                        }
                        try {
                            while (true) {
                                try { check() } catch (error: NativeActAbort) {
                                    if (error.code == "TIMEOUT" && pendingScrollFailure != null) failAfterDeadline(error)
                                    recordFailure("scroll_cycle_check", error)
                                    throw error
                                }
                                val checkedAt = SystemClock.elapsedRealtimeNanos()
                                var checkFailure: NativeActAbort? = null
                                try { driver.check(chosen!!, ::check) }
                                catch (error: NativeActAbort) {
                                    if (error.code == "TARGET_NOT_STABLE") checkFailure = error
                                    else if (error.code == "TIMEOUT" && pendingScrollFailure != null) failAfterDeadline(error)
                                    else { recordFailure("scroll_cycle_check", error); throw error }
                                } catch (error: CaptureUnavailable) {
                                    if (pendingScrollFailure != null) failAfterDeadline(NativeActAbort("TIMEOUT"))
                                    recordFailure("scroll_cycle_check", error); throw error
                                } catch (error: Exception) {
                                    recordFailure("scroll_cycle_check", error); throw error
                                } finally { checkNs = SystemClock.elapsedRealtimeNanos() - checkedAt }
                                val guardFailure = checkFailure
                                if (guardFailure != null) {
                                    if (retryUnsentSwipe("scroll_cycle_check", guardFailure) {
                                            recordFailure("scroll_cycle_check", guardFailure)
                                        }) continue
                                    break
                                }
                                scrollInputAttempts++
                                stageStarted = SystemClock.elapsedRealtimeNanos()
                                var settled: InputCompletion? = null
                                try { settled = driver.input(request.action, chosen, null, ::check) }
                                catch (error: NativeActAbort) {
                                    if (error.code == "TIMEOUT" && pendingScrollFailure != null) failAfterDeadline(error)
                                    recordFailure("scroll_cycle_input", error); throw error
                                } catch (error: CaptureUnavailable) {
                                    if (pendingScrollFailure != null) failAfterDeadline(NativeActAbort("TIMEOUT"))
                                    recordFailure("scroll_cycle_input", error); throw error
                                } catch (error: Exception) {
                                    recordFailure("scroll_cycle_input", error); throw error
                                } finally { inputNs = SystemClock.elapsedRealtimeNanos() - stageStarted }
                                val completion = settled ?: error("scrollUntil input returned no completion")
                                if (completion.code == "TARGET_NOT_STABLE" && inputNotDispatched(completion)) {
                                    inputStatus = completion.status
                                    if (retryUnsentSwipe("scroll_cycle_input", NativeActAbort("TARGET_NOT_STABLE")) {
                                            recordInput(completion, "scroll_cycle_input")
                                        }) continue
                                    break
                                }
                                if (pendingScrollFailure != null && completion.code == "TIMEOUT" &&
                                    inputNotDispatched(completion)) failAfterDeadline(NativeActAbort("TIMEOUT"))
                                recordInput(completion, "scroll_cycle_input")
                                inputStatus = completion.status
                                if (completion.effect != "not_applied") effect = completion.effect
                                if (completion.status != "completed") throw NativeActAbort(inputFailure(completion))
                                pendingScrollFailure = null
                                recordPendingScrollFailure = null
                                scrollInputsCompleted++
                                swipes++
                                stageStarted = SystemClock.elapsedRealtimeNanos()
                                try { searchFrame = sample(true); nextCapture = searchFrame.captureSeq }
                                finally { sampleNs = SystemClock.elapsedRealtimeNanos() - stageStarted }
                                break
                            }
                        } finally {
                            // Guard, input (including SDK completion), and the
                            // next sample are disjoint costs of this real swipe.
                            Log.i("ViloxTiming", JSONObject().put("event", "scroll_until_cycle_timing")
                                .put("actionId", request.actionId).put("sessionId", request.sessionId).put("sequence", request.sequence)
                                .put("inputCaptureSeq", inputCapture).put("nextCaptureSeq", nextCapture ?: JSONObject.NULL)
                                .put("inputAttemptCount", scrollInputAttempts).put("inputCount", scrollInputsCompleted)
                                .put("checkNs", checkNs ?: JSONObject.NULL).put("inputNs", inputNs ?: JSONObject.NULL)
                                .put("sampleNs", sampleNs ?: JSONObject.NULL).put("inputStatus", inputStatus ?: JSONObject.NULL)
                                .put("totalNs", SystemClock.elapsedRealtimeNanos() - cycleStarted).toString())
                        }
                    }
                } else if (kind == "setChecked" && checked(chosen) == request.action.checked) {
                    // Ensuring an already-held state needs no input event.
                } else {
                    if (kind == "setChecked" && chosen!!.point == null) {
                        chosen = admit(sample(true, waitForForeground = true), request.target!!, true,
                            identity = request.targetIdentity).target
                    }
                    var pendingFailure: InputCompletion? = null
                    fun failPending(fallback: NativeActAbort): Nothing {
                        pendingFailure?.let {
                            recordInput(it, "input")
                            throw NativeActAbort(inputFailure(it))
                        }
                        throw fallback
                    }
                    while (true) {
                        try { check() } catch (error: NativeActAbort) {
                            if (error.code == "TIMEOUT" && pendingFailure != null) failPending(error)
                            throw error
                        }
                        val settled = try { driver.input(request.action, chosen, destination, ::check) }
                        catch (error: NativeActAbort) {
                            if (error.code == "TIMEOUT" && pendingFailure != null) failPending(error)
                            throw error
                        } catch (error: CaptureUnavailable) {
                            if (pendingFailure != null) failPending(NativeActAbort("TIMEOUT"))
                            throw error
                        }
                        if (settled.code == "TARGET_NOT_STABLE" && inputNotDispatched(settled) &&
                            inputTarget != null && chosen != null) {
                            val currentTarget = chosen!!
                            val spec = inputTarget!!
                            if (pendingFailure == null) pendingFailure = settled
                            readiness("live_guard_changed", currentTarget.frame, first = currentTarget)
                            Log.i("ViloxTiming", JSONObject().put("event", "act_preinput_changed")
                                .put("actionId", request.actionId).put("sessionId", request.sessionId)
                                .put("phase", phase).put("reason", settled.code).put("origin", "input")
                                .put("preflightCode", settled.preflightCode ?: JSONObject.NULL)
                                .put("captureSeq", currentTarget.frame.captureSeq).toString())
                            try {
                                val resolved = admit(sample(pointer, waitForForeground = true), spec, pointer,
                                    if (kind == "drag" || kind == "swipe") request.action.to else null,
                                    stabilize = kind != "scrollUntil",
                                    identity = if (spec === request.target) request.targetIdentity else null)
                                frame = resolved.frame
                                chosen = resolved.target
                                destination = resolved.destination
                                targetInfo = chosen?.info()
                            } catch (error: NativeActAbort) {
                                if (error.code == "TIMEOUT") failPending(error)
                                throw error
                            } catch (error: CaptureUnavailable) {
                                failPending(NativeActAbort("TIMEOUT"))
                                throw error
                            }
                            if (kind == "setChecked" && chosen?.let { checked(it) == request.action.checked } == true) break
                            continue
                        }
                        if (pendingFailure != null && settled.code == "TIMEOUT" && inputNotDispatched(settled)) {
                            failPending(NativeActAbort("TIMEOUT"))
                        }
                        recordInput(settled, "input")
                        effect = settled.effect
                        if (settled.status != "completed") throw NativeActAbort(inputFailure(settled))
                        break
                    }
                }
            } finally { actMs = now() - acting }
            // The final blocking injection may cross the action deadline or a
            // session stop. The effect is already recorded, so report that
            // failure with its applied/unknown evidence before verify/capture.
            check()
            val verifying = now()
            phase = "verify"; phaseStarted = verifying
            try {
                val verify = request.verify
                val mustVerify = kind == "setChecked" || replacedValue != null ||
                    verify != null && verify.kind != "none"
                while (mustVerify) {
                    check()
                    val checkedMatches = if (kind == "setChecked") {
                        val fresh = sample(false)
                        val found = target(fresh, request.target!!, false, actionable = false,
                            identity = request.targetIdentity)
                        val samePath = found?.ref == chosen?.ref
                        val originalIdentity = chosen?.frame?.identities?.get(chosen?.ref)
                        val observedIdentity = fresh.identities[found?.ref]
                        val sameIdentity = observedIdentity == originalIdentity
                        val matched = samePath && sameIdentity &&
                            found != null && checked(found) == request.action.checked
                        // Retain this actual predicate read, not another AX
                        // query after timeout. Injection ACK and checked state
                        // are separate facts; a mismatch must remain visible.
                        lastCheckedVerification = JSONObject().put("captureSeq", fresh.captureSeq)
                            .put("observedAtMs", now()).put("windowId", fresh.windowId)
                            .put("viewport", JSONArray(listOf(fresh.width, fresh.height)))
                            .put("inputCaptureSeq", chosen?.frame?.captureSeq ?: JSONObject.NULL)
                            .put("inputWindowId", chosen?.frame?.windowId ?: JSONObject.NULL)
                            .put("inputNodeRef", chosen?.ref ?: JSONObject.NULL)
                            .put("observedNodeRef", found?.ref ?: JSONObject.NULL)
                            .put("samePath", samePath).put("sameIdentity", sameIdentity)
                            .put("requestedChecked", request.action.checked)
                            .put("inputChecked", chosen?.node?.let { NativeNodeFacts.value(it, "checked") } ?: JSONObject.NULL)
                            .put("observedChecked", found?.node?.let { NativeNodeFacts.value(it, "checked") } ?: JSONObject.NULL)
                            .put("observedVisible", found?.node?.let { NativeNodeFacts.value(it, "visible") } ?: JSONObject.NULL)
                            .put("observedEnabled", found?.node?.let { NativeNodeFacts.value(it, "enabled") } ?: JSONObject.NULL)
                            .put("inputBounds", chosen?.bounds?.let { JSONArray(it.toArray().toList()) } ?: JSONObject.NULL)
                            .put("observedBounds", found?.bounds?.let { JSONArray(it.toArray().toList()) } ?: JSONObject.NULL)
                            .put("inputPoint", chosen?.point?.let { JSONArray(listOf(it.first, it.second)) } ?: JSONObject.NULL)
                            .put("matched", matched)
                        matched
                    } else true
                    val replaceMatches = replacedValue == null || chosen?.let { driver.value(it, ::check) }?.let { it.first != replacedValue } == true
                    val matched = checkedMatches && replaceMatches && when (verify?.kind ?: "none") {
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
                timing = timing(), after = after, diagnostics = diagnostics())
        } catch (error: Exception) {
            if (!failureBoundaryObserved) recordFailure("native_act", error)
            when (phase) {
                "resolve" -> resolveMs = now() - phaseStarted
                "wait" -> waitMs = now() - phaseStarted
                "act" -> actMs = now() - phaseStarted
                "verify" -> verifyMs = now() - phaseStarted
            }
            val failure = when (error) {
                is NativeActAbort -> error.code
                // A capture read exhausts only at the action deadline; inside
                // one action it is never a broken tree, it is the TIMEOUT.
                is CaptureUnavailable -> "TIMEOUT"
                is ExecutionSession.Stopped -> "CANCELLED"
                is ReadAbandoned -> "CANCELLED"
                is IllegalArgumentException -> "INVALID_REQUEST"
                else -> "TARGET_NOT_STABLE"
            }
            terminalFailure = failure
            // Keep the native failure category without logging exception
            // messages, which can contain entered text or provider data.
            Log.i("ViloxTiming", JSONObject().put("event", "act_failure").put("phase", phase)
                .put("actionId", request.actionId).put("sessionId", request.sessionId).put("sequence", request.sequence)
                .put("failure", failure).put("exceptionType", error.javaClass.name)
                .put("preflightCode", (error as? NativePreflight.Rejected)?.code?.name ?: JSONObject.NULL)
                .put("effect", effect).put("inputAttemptCount", scrollInputAttempts).put("inputCount", scrollInputsCompleted).toString())
            return NativeActResult(request.actionId, request.sessionId, effect, failure, targetInfo, candidates,
                timing(), after, diagnostics())
        } finally {
            lastScrollFrame?.let { original ->
                // Reuse the last actual predicate frame; a terminal failure must not manufacture a new observation.
                val terminal = JSONObject(original.toString()).put("phase", "terminal").put("inputAttemptCount", scrollInputAttempts)
                    .put("inputCount", scrollInputsCompleted).put("effect", effect).put("failure", terminalFailure ?: JSONObject.NULL)
                Log.i("ViloxTiming", terminal.toString())
            }
            try {
                Log.i("ViloxTiming", JSONObject().put("event", "act_readiness_terminal")
                    .put("actionId", request.actionId).put("sessionId", request.sessionId).put("sequence", request.sequence)
                    .put("phase", phase).put("kind", request.action.kind).put("sampleCount", sampleCount)
                    .put("invalidatedReads", invalidatedReads).put("decisions", JSONObject(readinessDecisions as Map<*, *>))
                    .put("foregroundMisses", foregroundMisses).put("foregroundWaitMs", foregroundWaitMs)
                    .put("lastReadiness", lastReadiness ?: JSONObject.NULL)
                    .put("effect", effect).put("failure", terminalFailure ?: JSONObject.NULL).toString())
                // Frozen values only: even an already released first sample's
                // JSON remains readable. No SDK handles, text or new reads are
                // used, and logging happens after all contacts have closed.
                val frames = linkedMapOf<String, Pair<ActFrame, MutableList<String>>>()
                fun keep(frame: ActFrame?, role: String) {
                    frame ?: return
                    frames.getOrPut(frame.captureSeq) { frame to mutableListOf() }.second.add(role)
                }
                keep(firstSample, "first_sample"); keep(lastSample, "last_sample")
                keep(chosen?.frame, "input"); keep(destination?.frame, "destination")
                keep(firstSelection?.frame, "first_selection"); keep(lastSelection?.frame, "last_selection")
                fun record(event: String) = JSONObject().put("event", event).put("actionId", request.actionId)
                    .put("sessionId", request.sessionId).put("sequence", request.sequence).put("kind", request.action.kind)
                lastCheckedVerification?.let { facts ->
                    Log.i("ViloxTiming", record("act_checked_verification")
                        .put("phase", "terminal").put("lastVerification", facts)
                        .put("effect", effect).put("failure", terminalFailure ?: JSONObject.NULL).toString())
                }
                for ((frame, roles) in frames.values) {
                    Log.i("ViloxTiming", record("act_frame").put("captureSeq", frame.captureSeq).put("roles", JSONArray(roles))
                        .put("app", frame.app).put("windowId", frame.windowId).put("generation", frame.generation)
                        .put("sampledAtMs", (if (frame === firstSample) firstSampleAt else if (frame === lastSample) lastSampleAt else null) ?: JSONObject.NULL)
                        .put("presentationNs", frame.presentation ?: JSONObject.NULL).put("viewport", JSONArray(listOf(frame.width, frame.height)))
                        .put("displayRotation", frame.rotation ?: JSONObject.NULL)
                        .put("sampleCount", sampleCount).put("invalidatedReads", frame.invalidatedReads)
                        .put("nodeCount", frame.identities.size).put("effect", effect).put("failure", terminalFailure ?: JSONObject.NULL).toString())
                    // Successful actions need only the small identity/target
                    // summaries. Failed actions retain their actual page
                    // structure, one node per line to avoid logcat truncation.
                    fun nodes(values: JSONArray, parent: String?) {
                        for (index in 0 until values.length()) {
                            val node = values.getJSONObject(index)
                            val ref = node.getString("nodeId")
                            val output = record("act_frame_node").put("captureSeq", frame.captureSeq)
                                .put("nodeRef", ref).put("parentRef", parent ?: JSONObject.NULL).put("index", index)
                            for (field in listOf("id", "class", "role", "bounds", "visible", "enabled", "clickable", "checked", "scrollable", "editable", "focused", "unavailableFields"))
                                if (node.has(field)) output.put(field, node.get(field))
                            Log.i("ViloxTiming", output.toString())
                            nodes(node.getJSONArray("children"), ref)
                        }
                    }
                    if (terminalFailure != null) nodes(frame.nodes, null)
                }
                for ((position, selection) in listOf("first" to firstSelection, "last" to lastSelection)) {
                    selection ?: continue
                    Log.i("ViloxTiming", record("act_selection").put("position", position)
                        .put("captureSeq", selection.frame.captureSeq).put("matchCount", selection.matchCount)
                        .put("nodeRef", selection.nodeRef ?: JSONObject.NULL).toString())
                }
            } finally { retained.forEach { it.close() } }
        }
    }
    private fun inputFailure(completion: InputCompletion): String = when (completion.code) {
        "INPUT_GEOMETRY_CHANGED", "INPUT_GEOMETRY_UNAVAILABLE" -> completion.code
        "TARGET_NOT_FOUND", "TARGET_NOT_VISIBLE", "TARGET_NOT_ENABLED", "TARGET_FACT_UNAVAILABLE",
        "NATIVE_ACT_TARGET_MISMATCH",
        "TARGET_COVERED", "TARGET_NOT_STABLE" -> completion.code
        "TIMEOUT", "CANCELLED", "VERIFY_FAILED", "APP_NOT_FOREGROUND" -> completion.code
        "EXECUTION_SESSION_STOPPING" -> "CANCELLED"
        else -> if (completion.status == "interrupted") "INJECTION_UNCONFIRMED" else "INJECTION_FAILED"
    }
    companion object {
        private fun knownBoolean(node: JSONObject, field: String): Boolean = NativeNodeFacts.value(node, field) as? Boolean
            ?: throw NativeActAbort("TARGET_FACT_UNAVAILABLE")
        private fun checked(target: ActTarget?): Boolean = target?.node?.let { knownBoolean(it, "checked") }
            ?: throw NativeActAbort("TARGET_FACT_UNAVAILABLE")
        fun bounds(node: JSONObject): TouchRect = (NativeNodeFacts.value(node, "bounds") as? JSONArray
            ?: throw NativeActAbort("TARGET_FACT_UNAVAILABLE")).let { TouchRect(it.getInt(0), it.getInt(1), it.getInt(2), it.getInt(3)) }
        private fun nodePath(frame: ActFrame, selected: JSONObject): List<JSONObject> {
            fun visit(tree: JSONArray, parents: List<JSONObject>): List<JSONObject>? {
                for (index in 0 until tree.length()) {
                    val node = tree.getJSONObject(index)
                    val path = parents + node
                    if (node.getString("nodeId") == selected.getString("nodeId")) return path
                    visit(node.getJSONArray("children"), path)?.let { return it }
                }
                return null
            }
            return visit(frame.nodes, emptyList()) ?: throw NativeActAbort("TARGET_FACT_UNAVAILABLE")
        }
        private fun clipped(frame: ActFrame, selected: JSONObject): TouchRect? {
            var box = TouchRect(0, 0, frame.width, frame.height)
            for (node in nodePath(frame, selected)) box = box.intersect(bounds(node)) ?: return null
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
