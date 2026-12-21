package dev.vilox.mobile

import android.app.UiAutomation
import android.content.Context
import android.content.Intent
import android.graphics.Rect
import android.os.Build
import android.os.SystemClock
import android.view.InputDevice
import android.view.InputEvent
import android.view.KeyEvent
import android.view.MotionEvent
import android.view.ViewConfiguration
import android.view.accessibility.AccessibilityNodeInfo
import android.view.accessibility.AccessibilityWindowInfo
import androidx.core.view.accessibility.AccessibilityNodeInfoCompat
import java.lang.reflect.InvocationTargetException
import org.json.JSONObject
import dev.vilox.mobile.protocol.NativeExecutionReply
import dev.vilox.mobile.protocol.PROTOCOL_VERSION
import dev.vilox.mobile.protocol.NativeActAction
import dev.vilox.mobile.protocol.NativeActRequest
import dev.vilox.mobile.protocol.NativeActResult
import dev.vilox.mobile.protocol.NativeActTargetIdentity

internal data class NativeOperationSupport(val status: String, val basis: String)

internal fun nativeOperationSupport(operation: String, sdk: Int): NativeOperationSupport {
    if (sdk < 30 && operation in listOf("tap", "longPress", "doubleTap", "swipe", "gesture", "drag", "pinch"))
        return NativeOperationSupport("unsupported", "Android API $sdk does not expose the exact owned window touch region required for pointer input")
    return NativeOperationSupport("available", "UiAutomation exposes this operation; completion is returned by the current RPC")
}

internal fun nativeActSupport(sdk: Int): JSONObject = JSONObject()
    .put("actions", org.json.JSONArray(if (sdk >= 30) listOf("tap", "longPress", "doubleTap", "type", "key", "swipe", "drag", "scrollUntil", "pinch", "setChecked") else listOf("type", "key")))
    .put("selectorFields", org.json.JSONArray(listOf("id", "class", "package", "role", "text", "label", "placeholder", "hint", "enabled", "visible", "clickable", "checked", "focused", "scrollable", "selected", "editable")))
    .put("selectorOperators", org.json.JSONArray(listOf("identity", "and", "or", "descendant", "filter", "nth")))
    .put("textMatches", org.json.JSONArray(listOf("exact", "contains")))
    .put("regexDialect", "none").put("regexFlags", org.json.JSONArray())
    .put("typeModes", org.json.JSONArray(listOf("replace", "append", "keys")))
    .put("keys", org.json.JSONArray(listOf("Enter", "Backspace", "Escape", "Back", "Home", "Tab")))
    .put("verifyKinds", org.json.JSONArray(listOf("none", "valueEquals", "gone", "appears")))
    .put("captureKinds", org.json.JSONArray(listOf("none", "afterScreenshot", "afterTreeDiff")))

internal data class ExecuteOutcome(val status: String, val code: String, val partial: Boolean)

private class AppendReadback(
    val refresh: Boolean,
    val after: String? = null,
    val readbackErrorType: String? = null,
    val atTextLimit: Boolean = false,
    val samples: Int = 1,
)

private fun NativeCapture.readAppendResult(
    node: AccessibilityNodeInfo,
    completion: InputCompletion,
    maxTextLengthBefore: Int,
    protectedInput: Boolean,
    baseline: String?,
    actionDeadline: Long,
    current: () -> Unit,
): AppendReadback {
    // Compose may acknowledge ACTION_PASTE before publishing its new AX text.
    // Observe the original editor only, within the caller's remaining budget.
    val deadline = minOf(actionDeadline, SystemClock.uptimeMillis() + 500L)
    val editorId = node.viewIdResourceName
    val editorClass = node.className
    val window = node.windowId
    var refreshed = false
    var samples = 0
    try {
        while (true) {
            val beforeRead = generation()
            samples++
            refreshed = node.refresh()
            if (!refreshed || node.windowId != window || node.viewIdResourceName != editorId ||
                node.className != editorClass || !node.isEditable || node.isPassword != protectedInput) {
                return AppendReadback(refreshed, samples = samples)
            }
            val after = TextEdit.exposedValue(node.text?.toString(), true,
                AccessibilityNodeInfoCompat.wrap(node).isShowingHintText)
            if (completion.status != "completed" || completion.effect != "applied" || completion.partial ||
                protectedInput || !node.isFocused || after != baseline) {
                return AppendReadback(true, after, samples = samples)
            }
            val atLimit = maxTextLengthBefore > 0 && node.maxTextLength == maxTextLengthBefore &&
                baseline?.length == maxTextLengthBefore
            if (atLimit || SystemClock.uptimeMillis() >= deadline) {
                return AppendReadback(true, after, atTextLimit = atLimit, samples = samples)
            }
            waitActChange(beforeRead, deadline, current)
        }
    } catch (error: Exception) {
        return AppendReadback(refreshed, readbackErrorType = nativeDiagnosticExceptionType(error), samples = samples)
    }
}

internal fun executeCompletionOutcome(
    completion: InputCompletion,
    append: Boolean,
    appendAfter: String?,
    appendBaseline: String?,
    atTextLimit: Boolean = false,
): ExecuteOutcome {
    if (append && !atTextLimit && completion.status == "completed" && (appendAfter == null || appendAfter == appendBaseline)) {
        return ExecuteOutcome("failed", "TEXT_MUTATION_UNCONFIRMED", true)
    }
    return ExecuteOutcome(
        if (completion.status == "interrupted") "failed" else completion.status,
        completion.code,
        completion.partial,
    )
}

/** Operation selection is separate from capture and from the owned event sequence. */
internal class NativeExecutor(private val ui: UiAutomation, private val session: ExecutionSession, private val systemApps: List<String>, private val context: Context, private val userId: Int, commandScript: String) {
    private data class InputGeometryFact(val phase: String, val time: Long, val index: Int,
        val event: NativeEvent?, val geometry: InputDisplayGeometry?, val errorType: String?,
        val guardActive: Boolean, val contactOpen: Boolean, val accepted: Boolean?,
        val injectionErrorType: String?, val injectionErrorAt: String?)
    @Suppress("DEPRECATION")
    private val inputDisplay = (context.getSystemService(Context.WINDOW_SERVICE) as android.view.WindowManager).defaultDisplay
    @Suppress("DEPRECATION")
    private fun inputGeometry(): InputDisplayGeometry {
        val size = android.graphics.Point().also { inputDisplay.getRealSize(it) }
        return InputDisplayGeometry(inputDisplay.rotation, size.x, size.y)
    }
    private data class PointerTiming(val phase: String, val downTime: Long, val eventTime: Long,
        val injectStart: Long, val injectEnd: Long, val accepted: Boolean?)
    // The execution session admits one UI operation. Collect only this Act's
    // tap events; logging between contacts would change gesture timing.
    private var pointerTiming: MutableList<PointerTiming>? = null
    private var pressCadence: MutableList<PressCadenceFact>? = null
    private var activeAct: NativeActRequest? = null
    private var keyboardSwitchWindow: Int? = null
    @Volatile private var selectedApp: String? = null
    private val observationScope: (String) -> Boolean = { app -> app in systemApps || app == selectedApp }
    @Suppress("DEPRECATION")
    private val capture = NativeCapture(ui, session,
        displayRotation = { inputDisplay.rotation },
        displaySize = { android.graphics.Point().also { inputDisplay.getRealSize(it) } },
        inScope = observationScope)
    private val appCommand = AppCommand(ui, commandScript, userId)
    @Suppress("DEPRECATION")
    private val appFocus = AppFocus(ui, userId,
        (context.getSystemService(Context.WINDOW_SERVICE) as android.view.WindowManager).defaultDisplay.displayId,
        Build.VERSION.SDK_INT)

    private fun validateLiveTargetIdentity(node: AccessibilityNodeInfo, source: NativeCapture.ActFrame,
                                           identity: NativeActTargetIdentity) {
        validateTargetIdentity(
            id = node.viewIdResourceName,
            className = node.className?.toString(),
            enabled = node.isEnabled,
            editable = node.isEditable,
            identity = identity,
        )
        val packageName = node.packageName?.toString()
            ?: throw NativeActAbort("TARGET_FACT_UNAVAILABLE")
        if (packageName != source.app || node.windowId != source.windowId) {
            throw NativeActAbort("NATIVE_ACT_TARGET_MISMATCH")
        }
    }

    init {
        require(systemApps.isNotEmpty()) { "system native Apps required" }
        require(userId >= 0) { "explicit Android user required" }
    }
    fun observe(projection: String, current: () -> Unit): JSONObject = capture.observe(projection, current)
    fun candidate(current: () -> Unit, fields: Set<String>? = null): JSONObject = capture.candidate(current, fields)
    @Suppress("DEPRECATION")
    fun appContext(expectedSessionId: String, current: () -> Unit = {}): JSONObject {
        current()
        require(expectedSessionId == session.id) { "execution session changed" }
        val app = appFocus.current(current) ?: "unknown"
        current()
        return JSONObject().put("deviceId", session.deviceId).put("sessionId", session.id).put("appContext", app)
    }
    fun close() = capture.close()

    fun verifySdk() = appCommand.verifySdk()

    fun act(request: NativeActRequest, task: ExecutionSession.Task, callerCurrent: () -> Unit): NativeActResult {
        val check = { session.checkCurrent(task); callerCurrent() }
        if (request.app.isBlank()) return NativeActResult(request.actionId, request.sessionId, "not_applied", "INVALID_REQUEST",
            timing = dev.vilox.mobile.protocol.NativeActTiming(0, 0, 0, 0))
        selectedApp = request.app
        if (request.action.kind != "scrollUntil") keyboardSwitchWindow = null
        val scoped = object : ActDriver by actDriver {
            override fun input(action: NativeActAction, target: ActTarget?, destination: ActTarget?, current: () -> Unit): InputCompletion {
                val scopedCurrent = {
                    current()
                    ui.withObservationRoot(observationScope) { root ->
                        if (root?.packageName?.toString() != request.app) throw NativeActAbort("APP_NOT_FOREGROUND")
                    }
                }
                // Press and scrollUntil contacts validate scope at each DOWN
                // boundary. Other operations retain per-step scoped checks.
                current()
                return actDriver.inputWithControlCheck(action, target, destination, scopedCurrent, current, task.deadlineMs)
            }
        }
        val timing = if (request.action.kind in setOf("tap", "doubleTap", "setChecked")) mutableListOf<PointerTiming>() else null
        pointerTiming = timing
        val cadence = mutableListOf<PressCadenceFact>()
        pressCadence = cadence
        activeAct = request
        return try { NativeAct(scoped).run(request, check, task.deadlineMs) }
        finally {
            pointerTiming = null
            pressCadence = null
            activeAct = null
            cadence.forEach { fact ->
                android.util.Log.i("ViloxTiming", JSONObject().put("event", "act_press_cadence")
                    .put("actionId", request.actionId).put("sessionId", request.sessionId)
                    .put("sequence", request.sequence).put("kind", request.action.kind)
                    .put("phase", fact.phase).put("timeMs", fact.time)
                    .put("firstUpEventTimeMs", fact.firstUp ?: JSONObject.NULL)
                    .put("maximumGapMs", fact.maximumGap).put("failure", fact.failure ?: JSONObject.NULL).toString())
            }
            timing?.forEachIndexed { index, event ->
                android.util.Log.i("ViloxTiming", JSONObject().put("event", "act_pointer_injection")
                    .put("actionId", request.actionId).put("sessionId", request.sessionId).put("index", index)
                    .put("sequence", request.sequence).put("kind", request.action.kind)
                    .put("phase", event.phase).put("downTimeMs", event.downTime).put("eventTimeMs", event.eventTime)
                    .put("injectStartMs", event.injectStart).put("injectEndMs", event.injectEnd)
                    .put("doubleTapTimeoutMs", ViewConfiguration.getDoubleTapTimeout())
                    .put("accepted", event.accepted ?: JSONObject.NULL).toString())
            }
        }
    }

    private val actDriver = object : ActDriver {
        private val nativeFrames = java.util.IdentityHashMap<ActFrame, NativeCapture.ActFrame>()
        override fun sample(pointer: Boolean, deadline: Long, current: () -> Unit): ActFrame {
            if (pointer && Build.VERSION.SDK_INT < 30) throw NativeActAbort("TARGET_FACT_UNAVAILABLE")
            var source = capture.actFrame(deadline, pointer, current)
            // Switching between regular and protected editors can replace the IME.
            // Its temporary absence exposes controls that will immediately move.
            while (activeAct?.action?.kind == "scrollUntil" && keyboardSwitchWindow == source.windowId && source.app == selectedApp &&
                source.windows.none { it.type == AccessibilityWindowInfo.TYPE_INPUT_METHOD } &&
                source.targets.values.any { it.isEditable && it.isFocused }) {
                val generation = source.generation
                source.close()
                capture.waitActChange(generation, deadline, current)
                source = capture.actFrame(deadline, pointer, current)
            }
            if (activeAct?.action?.kind == "scrollUntil") keyboardSwitchWindow = null
            lateinit var frame: ActFrame
            frame = ActFrame(source.app, source.width, source.height, source.windowId, source.nodes,
                source.targets, source.presentation, source.generation, source::geometry,
                { nativeFrames.remove(frame); source.close() }, source.captureSeq, source.invalidatedReads, source.rotation)
            nativeFrames[frame] = source
            return frame
        }

        override fun check(target: ActTarget, current: () -> Unit) {
            val source = checkNotNull(nativeFrames[target.frame])
            val node = target.ref?.let { source.targets[it] }
            val identity = activeAct?.targetIdentity
            if (node != null) {
                val refreshed = if (identity == null) node.refresh() else try {
                    node.refresh()
                } catch (stopped: ExecutionSession.Stopped) { throw stopped }
                    catch (abandoned: ReadAbandoned) { throw abandoned }
                    catch (abort: NativeActAbort) { throw abort }
                    catch (_: Exception) { throw NativeActAbort("TARGET_FACT_UNAVAILABLE") }
                if (!refreshed) throw NativeActAbort(if (identity == null) "TARGET_NOT_FOUND" else "TARGET_FACT_UNAVAILABLE")
                if (identity != null) validateLiveTargetIdentity(node, source, identity)
                if (!node.isVisibleToUser && !(target.textInput && node.isEditable && node.isFocused))
                    throw NativeActAbort("TARGET_NOT_VISIBLE")
                if (!node.isEnabled) throw NativeActAbort("TARGET_NOT_ENABLED")
                // The guard compares this target's facts. Descendant input
                // routing is checked separately against the owned frame below.
                val live = if (identity == null) {
                    capture.temporaryTree(node, source.width, source.height, "act", source.targets.values,
                        descendants = false).getJSONObject(0)
                } else try {
                    capture.temporaryTree(node, source.width, source.height, "act", source.targets.values,
                        descendants = false).getJSONObject(0)
                } catch (stopped: ExecutionSession.Stopped) { throw stopped }
                    catch (abandoned: ReadAbandoned) { throw abandoned }
                    catch (abort: NativeActAbort) { throw abort }
                    catch (_: Exception) { throw NativeActAbort("TARGET_FACT_UNAVAILABLE") }
                val old = target.node!!
                // An explicit custom scroll region can lack this unused fact.
                // Implicit regions must resolve {scrollable:true}, and known
                // scrollable values retain their original live comparison.
                val fields = if (target.allowDescendantHit && NativeNodeFacts.value(old, "scrollable") == null)
                    NativeNodeFacts.targetFields - "scrollable" else NativeNodeFacts.targetFields
                if (NativeNodeFacts.unavailable(old, fields) || NativeNodeFacts.unavailable(live, fields)) throw NativeActAbort("TARGET_FACT_UNAVAILABLE")
                for (field in fields) {
                    if (NativeNodeFacts.value(old, field)?.toString() != NativeNodeFacts.value(live, field)?.toString()) throw NativeActAbort("TARGET_NOT_STABLE")
                }
                target.point?.let { point -> requireNodeHit(target, source, point) }
            }
            current()
        }
        override fun value(target: ActTarget, current: () -> Unit): Pair<String, Boolean>? {
            current()
            val captured = target.node ?: return null
            val required = listOf("package", "editable", "text", "inputProtection")
            if (NativeNodeFacts.unavailable(captured, required)) throw NativeActAbort("TARGET_FACT_UNAVAILABLE")
            val node = nativeFrames[target.frame]?.targets?.get(target.ref) ?: return null
            if (!node.refresh() || node.packageName?.toString() != target.frame.app || !node.isEditable) return null
            return TextEdit.exposedValue(node.text?.toString(), node.isEditable, AccessibilityNodeInfoCompat.wrap(node).isShowingHintText) to node.isPassword
        }
        override fun awaitChange(generation: Long, deadline: Long, current: () -> Unit) = capture.waitActChange(generation, deadline, current)
        override fun generation(): Long = capture.generation()
        override fun screenshot(current: () -> Unit) = capture.actScreenshot(current)
        override fun input(action: NativeActAction, target: ActTarget?, destination: ActTarget?, current: () -> Unit): InputCompletion =
            inputWithControlCheck(action, target, destination, current, current)

        fun inputWithControlCheck(action: NativeActAction, target: ActTarget?, destination: ActTarget?,
                                  current: () -> Unit, checkpoint: () -> Unit, deadline: Long? = null): InputCompletion {
            // Waiting inside the admitted gesture needs cancellation/owner
            // checks. Press and scrollUntil DOWN boundaries validate the live
            // target; closing UP does not reselect an open contact's receiver.
            fun wait(duration: Long) = waitInputUntil(SystemClock.uptimeMillis() + duration, checkpoint)
            var appendNode: AccessibilityNodeInfo? = null
            var appendBaseline: String? = null
            var appendTextLength = 0
            var appendMaxTextLength = -1
            var appendProtected = false
            val body: (InputSequence) -> Boolean = when (action.kind) {
                "tap", "longPress", "doubleTap", "setChecked" -> {
                    val point = requireNotNull(target?.point)
                    val execute: (InputSequence) -> Boolean = { sequence -> pointerPress(sequence, point.first, point.second, action.kind == "doubleTap",
                        if (action.kind == "longPress") action.durationMs!! else 0, SystemClock::uptimeMillis,
                        cadence = { pressCadence?.add(it) }, wait = ::wait) }
                    execute
                }
                "key" -> {
                    val code = when (action.key) {
                        "Enter" -> KeyEvent.KEYCODE_ENTER; "Backspace" -> KeyEvent.KEYCODE_DEL
                        "Escape" -> KeyEvent.KEYCODE_ESCAPE; "Back" -> KeyEvent.KEYCODE_BACK
                        "Home" -> KeyEvent.KEYCODE_HOME; "Tab" -> KeyEvent.KEYCODE_TAB
                        else -> throw NativeActAbort("INVALID_REQUEST")
                    }
                    val node = target?.let { nativeFrames[it.frame]?.targets?.get(it.ref) }
                    if (target != null && (node == null || !node.isFocused && !node.isFocusable)) throw NativeActAbort("TARGET_FACT_UNAVAILABLE")
                    val execute: (InputSequence) -> Boolean = { sequence ->
                        (node == null || (node.isFocused || sequence.perform { node.performAction(AccessibilityNodeInfo.ACTION_FOCUS) }) &&
                            sequence.verify { node.refresh() && node.isFocused }) &&
                            sequence.send(NativeEvent("key", "down", code = code)) && sequence.send(NativeEvent("key", "up", code = code))
                    }
                    execute
                }
                "type" -> {
                    val inputFrame = checkNotNull(nativeFrames[target!!.frame])
                    val targetIdentity = activeAct?.targetIdentity
                    val node = inputFrame.targets[target.ref]
                        ?: throw NativeActAbort(if (targetIdentity == null) "TARGET_NOT_FOUND" else "TARGET_FACT_UNAVAILABLE")
                    if (!node.isEditable) throw NativeActAbort("TARGET_NOT_EDITABLE")
                    val initiallyFocused = node.isFocused
                    val editorId = node.viewIdResourceName
                    val editorClass = node.className?.toString()
                    val protectedInput = node.isPassword
                    if (!initiallyFocused && inputFrame.windows.any { it.type == AccessibilityWindowInfo.TYPE_INPUT_METHOD } &&
                        inputFrame.targets.values.any { it.isEditable && it.isFocused && it.isPassword != protectedInput }) {
                        keyboardSwitchWindow = inputFrame.windowId
                    }
                    val semantics = AccessibilityNodeInfoCompat.wrap(node)
                    val original = TextEdit.exposedValue(node.text?.toString(), true, semantics.isShowingHintText)
                    fun liveEditor(focused: Boolean, unchangedValue: Boolean): Boolean {
                        val refreshed = if (targetIdentity == null) node.refresh() else try {
                            node.refresh()
                        } catch (stopped: ExecutionSession.Stopped) { throw stopped }
                            catch (abandoned: ReadAbandoned) { throw abandoned }
                            catch (abort: NativeActAbort) { throw abort }
                            catch (_: Exception) { throw NativeActAbort("TARGET_FACT_UNAVAILABLE") }
                        if (targetIdentity != null) {
                            if (!refreshed) throw NativeActAbort("TARGET_FACT_UNAVAILABLE")
                            validateLiveTargetIdentity(node, inputFrame, targetIdentity)
                        } else if (!refreshed) return false
                        return node.windowId == target.frame.windowId && node.packageName?.toString() == target.frame.app &&
                            node.viewIdResourceName == editorId && node.className?.toString() == editorClass && node.isPassword == protectedInput &&
                            node.isEditable && node.isEnabled && node.isFocused == focused && (focused || node.isVisibleToUser) &&
                            (!unchangedValue || protectedInput || TextEdit.exposedValue(node.text?.toString(), true, semantics.isShowingHintText) == original)
                    }
                    val text = if (action.mode == "keys") null else when (action.mode) {
                        "replace" -> try {
                            TextEdit.value(true, original, action.text!!, protectedInput)
                        } catch (_: Exception) { throw NativeActAbort("TEXT_ACTION_UNSUPPORTED") }
                        else -> {
                            if (protectedInput) throw NativeActAbort("TEXT_ACTION_UNSUPPORTED")
                            action.text!!
                        }
                    }
                    if (action.mode != "keys" && !TextInput.supported(node, action.mode == "replace"))
                        throw NativeActAbort("TEXT_ACTION_UNSUPPORTED")
                    if (action.mode == "append" && action.text!!.isNotEmpty()) {
                        appendNode = node
                        appendBaseline = original
                        appendTextLength = action.text!!.length
                        appendMaxTextLength = node.maxTextLength
                        appendProtected = protectedInput
                    }
                    val keys = if (action.mode == "keys") android.view.KeyCharacterMap.load(android.view.KeyCharacterMap.VIRTUAL_KEYBOARD)
                        .getEvents(action.text!!.toCharArray()) ?: throw NativeActAbort("TEXT_ACTION_UNSUPPORTED") else null
                    { sequence ->
                        // A hidden editor must retain the real focus it owned
                        // at admission. Never refocus it after that proof is lost.
                        sequence.verify { liveEditor(initiallyFocused, true) } &&
                            (initiallyFocused || sequence.perform { node.performAction(AccessibilityNodeInfo.ACTION_FOCUS) }) &&
                            sequence.verify { liveEditor(true, action.mode == "append") } &&
                            if (keys != null) {
                                // Validate between closed key chords. Modifier
                                // contacts stay owned and released by InputSequence.
                                val chordKeys = mutableSetOf<Int>()
                                keys.all { event ->
                                    val accepted = (chordKeys.isNotEmpty() || sequence.verify { liveEditor(true, false) }) &&
                                        sequence.send(NativeEvent("key", if (event.action == KeyEvent.ACTION_DOWN) "down" else "up",
                                            code = event.keyCode, down = event.downTime, time = event.eventTime, metaState = event.metaState,
                                            scanCode = event.scanCode, repeatCount = event.repeatCount, flags = event.flags, deviceId = event.deviceId, source = event.source))
                                    if (accepted) {
                                        if (event.action == KeyEvent.ACTION_DOWN) chordKeys.add(event.keyCode) else chordKeys.remove(event.keyCode)
                                    }
                                    accepted
                                }
                            }
                            else sequence.perform {
                                // Focus actions can publish accessibility events
                                // before the text mutation. Re-fence at the
                                // mutation boundary so completion cannot be
                                // proven by those earlier events.
                                sequence.resetInputGeneration()
                                TextInput.perform(context, node, text!!, action.mode == "replace", original.length)
                            }
                    }
                }
                "swipe", "drag", "scrollUntil" -> {
                    val box = requireNotNull(target!!.bounds)
                    if (!box.nonempty) throw NativeActAbort("TARGET_NOT_VISIBLE")
                    val center = target.point!!
                    val from: Pair<Float, Float>
                    val to: Pair<Float, Float>
                    if (destination != null) { from = center; to = destination.point!! }
                    else {
                        val horizontal = action.direction == "left" || action.direction == "right"
                        // Vertical searches travel 70% of the viewport while retaining overlap between samples.
                        val verticalMargin = if (action.kind == "scrollUntil") .15f else .2f
                        val low = if (horizontal) box.left + (box.right - box.left) * .2f else box.top + (box.bottom - box.top) * verticalMargin
                        val high = if (horizontal) box.left + (box.right - box.left) * .8f else box.top + (box.bottom - box.top) * (1f - verticalMargin)
                        val forward = action.direction == "down" || action.direction == "right"
                        val start = if (forward) low else high
                        from = if (horizontal) start to center.second else {
                            val source = checkNotNull(nativeFrames[target.frame])
                            center.first to verticalScrollStart(target, source, box, center.first, start, forward)
                        }
                        to = if (horizontal) (if (forward) high else low) to center.second else center.first to (if (forward) high else low)
                    }
                    target.frame.geometry().requirePath(from, to)
                    if (destination == null) {
                        val source = checkNotNull(nativeFrames[target.frame])
                        for (i in 0..10) requireNodeHit(target, source,
                            from.first + (to.first - from.first) * i / 10 to from.second + (to.second - from.second) * i / 10)
                    }
                    val duration = action.durationMs ?: NativeIdentity.gestureDurationMs
                    val settleScroll = action.kind == "scrollUntil" ||
                        (action.kind == "swipe" && destination == null && action.durationMs == null && target.ref != null)
                    val execute: (InputSequence) -> Boolean = { sequence ->
                        var down = 0L
                        val first = NativeEvent("touch", "down", x = from.first, y = from.second)
                        var success = if (settleScroll) sequence.sendPrepared(first) {
                            // Admission may query AX. Start the real contact only
                            // after it succeeds; never backdate its event clock.
                            down = SystemClock.uptimeMillis()
                            first.copy(down = down, time = down)
                        } else {
                            down = SystemClock.uptimeMillis()
                            sequence.send(first.copy(down = down))
                        }
                        if (success && action.kind == "drag") wait(ViewConfiguration.getLongPressTimeout().toLong())
                        val movementStart = if (action.kind == "drag") SystemClock.uptimeMillis() else down
                        if (settleScroll) {
                            val sampleInterval = duration / 10
                            // End a container scroll at rest so the next tap
                            // doesn't merely cancel a fling. Stay within the
                            // existing gesture duration. Reserve
                            // AOSP's 100ms velocity history plus one existing
                            // sample interval for stationary MOVE observations
                            // before the final UP.
                            val movementDuration = duration - 100L - sampleInterval
                            var previousDispatchEnded = SystemClock.uptimeMillis()
                            while (success) {
                                waitInputUntil(minOf(movementStart + duration, previousDispatchEnded + sampleInterval), checkpoint)
                                // Use actual elapsed time and skip overdue
                                // points; synchronous dispatch must not cause
                                // a burst of old, fast movement samples.
                                val elapsed = SystemClock.uptimeMillis() - movementStart
                                val fraction = minOf(1.0, elapsed.toDouble() / movementDuration)
                                val remaining = 1 - fraction
                                val progress = (1 - remaining * remaining * remaining).toFloat()
                                success = sequence.send(NativeEvent("touch", "move",
                                    x = from.first + (to.first - from.first) * progress,
                                    y = from.second + (to.second - from.second) * progress, down = down))
                                if (elapsed >= duration) break
                                previousDispatchEnded = SystemClock.uptimeMillis()
                            }
                        } else {
                            for (i in 1..10) {
                                if (!success) break
                                // Synchronous dispatch time is part of this gesture,
                                // not an extra delay before every movement step.
                                waitInputUntil(movementStart + duration * i / 10, checkpoint)
                                success = sequence.send(NativeEvent("touch", "move", x = from.first + (to.first - from.first) * i / 10,
                                    y = from.second + (to.second - from.second) * i / 10, down = down))
                            }
                        }
                        success && sequence.send(NativeEvent("touch", "up", x = to.first, y = to.second, down = down))
                    }
                    execute
                }
                "pinch" -> {
                    val box = requireNotNull(target!!.bounds)
                    val center = target.point!!
                    val scale = action.scale!!.toFloat()
                    val radius = minOf(center.first - box.left - 1, box.right - center.first - 1,
                        center.second - box.top - 1, box.bottom - center.second - 1) / maxOf(1f, scale)
                    if (radius < 2) throw NativeActAbort("TARGET_NOT_VISIBLE")
                    fun points(fraction: Float): List<TouchPoint> {
                        val r = radius * (1 + (scale - 1) * fraction)
                        return listOf(TouchPoint(0, center.first - r, center.second), TouchPoint(1, center.first + r, center.second))
                    }
                    val source = checkNotNull(nativeFrames[target.frame])
                    for (i in 0..10) for (point in points(i / 10f)) {
                        target.frame.geometry().at(point.x.toDouble(), point.y.toDouble())
                        requireNodeHit(target, source, point.x to point.y)
                    }
                    val duration = action.durationMs!!
                    { sequence ->
                        val down = SystemClock.uptimeMillis()
                        var success = sequence.send(NativeEvent("touch", "down", down = down, pointers = points(0f).take(1))) &&
                            sequence.send(NativeEvent("touch", "pointerDown", down = down, pointers = points(0f), actionIndex = 1))
                        for (i in 1..10) {
                            if (!success) break
                            waitInputUntil(down + duration * i / 10, checkpoint)
                            success = sequence.send(NativeEvent("touch", "move", down = down, pointers = points(i / 10f)))
                        }
                        success && sequence.send(NativeEvent("touch", "pointerUp", down = down, pointers = points(1f), actionIndex = 1)) &&
                            sequence.send(NativeEvent("touch", "up", down = down, pointers = points(1f).take(1)))
                    }
                }
                else -> throw NativeActAbort("INVALID_REQUEST")
            }
            fun settleAppend(completion: InputCompletion): InputCompletion {
                if (appendNode == null) return completion
                val readback = capture.readAppendResult(appendNode!!, completion, appendMaxTextLength, appendProtected,
                    appendBaseline, deadline ?: SystemClock.uptimeMillis(), checkpoint)
                android.util.Log.i("ViloxTiming", JSONObject()
                    .put("event", "act_text_input")
                    .put("actionId", activeAct?.actionId ?: JSONObject.NULL)
                    .put("sessionId", activeAct?.sessionId ?: JSONObject.NULL)
                    .put("sequence", activeAct?.sequence ?: JSONObject.NULL)
                    .put("transport", "paste")
                    .put("beforeLength", appendBaseline?.length ?: JSONObject.NULL)
                    .put("afterLength", readback.after?.length ?: JSONObject.NULL)
                    .put("actionTextLength", appendTextLength)
                    .put("refresh", readback.refresh)
                    .put("readbackErrorType", readback.readbackErrorType ?: JSONObject.NULL)
                    .put("atTextLimit", readback.atTextLimit)
                    .put("readbackSamples", readback.samples)
                    .toString())
                val mutationUnconfirmed = completion.status == "completed" &&
                    !readback.atTextLimit && (readback.after == null || readback.after == appendBaseline)
                return if (mutationUnconfirmed) completion.copy(
                    effect = "unknown",
                    code = "TEXT_MUTATION_UNCONFIRMED",
                    diagnostics = completion.diagnostics?.copy(
                        effect = "unknown", code = "TEXT_MUTATION_UNCONFIRMED")) else completion
            }
            val expected = target?.takeIf { it.point != null }?.let(::geometryOf)
            if (expected == null) return settleAppend(InputSequence(sink, current, capture::generation).run(body))
            val request = activeAct
            val evidence = JSONObject().put("actionId", request?.actionId ?: JSONObject.NULL).put("sessionId", session.id)
                .put("sequence", request?.sequence ?: JSONObject.NULL).put("kind", action.kind)
                .put("captureSeq", target!!.frame.captureSeq).put("windowId", target.frame.windowId)
                .put("targetRef", target.ref ?: JSONObject.NULL)
                .put("targetBounds", target.bounds?.let { org.json.JSONArray(it.toArray().toList()) } ?: JSONObject.NULL)
                .put("destinationRef", destination?.ref ?: JSONObject.NULL)
            val contactAdmission = action.kind in setOf("tap", "longPress", "doubleTap", "scrollUntil")
            // A scrollUntil swipe has one touch-focus lease. Revalidate its
            // target/window/hit before DOWN; MOVE/UP retain owner/deadline and
            // per-event display guards without another AX-root roundtrip.
            val contactCurrent = if (contactAdmission) checkpoint else current
            return settleAppend(runPointerInput(expected, evidence, contactCurrent, {
                check(target, contactCurrent)
                destination?.let { check(it, contactCurrent) }
            }, body, checkFirstContact = contactAdmission, checkLaterContacts = action.kind != "doubleTap"))
        }
    }

    private fun geometryOf(target: ActTarget) = InputDisplayGeometry(requireNotNull(target.frame.rotation), target.frame.width, target.frame.height)

    private fun runPointerInput(expected: InputDisplayGeometry, evidence: JSONObject, current: () -> Unit,
        checkNextContact: () -> Unit,
        body: (InputSequence) -> Boolean, checkFirstContact: Boolean = false,
        checkLaterContacts: Boolean = true): InputCompletion {
        // Keep the admitted frame/target throughout this sequence. These
        // public display reads do not query AX or infer an app receiver.
        val facts = mutableListOf<InputGeometryFact>()
        var changed = false
        var geometryUnavailable = false
        var eventIndex = 0
        var downGuardRejected = false
        var downGuardExceptionType: String? = null
        var downGuardPreflightCode: String? = null
        lateinit var sequence: InputSequence
        fun record(phase: String, event: NativeEvent? = null, guardActive: Boolean = true,
            accepted: Boolean? = null, contactOpen: Boolean = sequence.contactOpen, failure: Exception? = null) {
            var errorType: String? = null
            val live = try { inputGeometry() } catch (error: Exception) {
                if (guardActive) geometryUnavailable = true
                errorType = error.javaClass.name
                null
            }
            if (guardActive && live != null && live != expected) changed = true
            // Buffer scalar facts only during contacts. Serialize and log
            // after cleanup so evidence does not change gesture cadence.
            facts.add(InputGeometryFact(phase, SystemClock.uptimeMillis(), eventIndex, event, live, errorType,
                guardActive, contactOpen, accepted, failure?.javaClass?.name, failure?.stackTrace?.firstOrNull()?.toString()))
        }
        val guarded = object : InputSink {
            override fun beforeInject(event: NativeEvent) {
                // Each guarded contact has live target/window/hit admission;
                // a doubleTap's second contact does not repeat that admission.
                // UP closes its existing touch focus and needs only the owner,
                // deadline and display checks, not another AX-root roundtrip.
                if (event.kind == "touch" && event.action == "down" &&
                    (if (sequence.completedTouchContacts == 0) checkFirstContact else checkLaterContacts)) {
                    try { checkNextContact() }
                    catch (error: NativePreflight.Rejected) {
                        downGuardRejected = true
                        downGuardExceptionType = nativeDiagnosticExceptionType(error)
                        downGuardPreflightCode = error.code.name
                        android.util.Log.i("ViloxTiming", JSONObject(evidence.toString())
                            .put("event", "act_next_contact_rejected").put("preflightCode", error.code.name).toString())
                        throw NativeActAbort("TARGET_NOT_STABLE")
                    } catch (error: Exception) {
                        downGuardRejected = true
                        downGuardExceptionType = nativeDiagnosticExceptionType(error)
                        throw error
                    }
                }
                record("before_dispatch", event)
                // InputSequence invokes this before tracking ownership or
                // incrementing mutations. A first-event rejection is known
                // not_applied; after DOWN it must close and stay unknown.
                if (geometryUnavailable) throw NativeActAbort("INPUT_GEOMETRY_UNAVAILABLE")
                if (changed) throw NativeActAbort("INPUT_GEOMETRY_CHANGED")
            }
            override fun inject(event: NativeEvent): Boolean = sink.inject(event)
            override fun afterInject(event: NativeEvent, accepted: Boolean?, contactOpen: Boolean, failure: Exception?) {
                // Only a confirmed ordinary UP closes the coordinate lease.
                // POINTER_UP retains another contact; failed/unknown UP and
                // cleanup CANCEL retain their original uncertainty semantics.
                val endedContact = accepted == true && event.kind == "touch" && event.action == "up" && !contactOpen
                record("after_dispatch", event, !endedContact, accepted, contactOpen, failure)
                eventIndex++
            }
        }
        sequence = InputSequence(guarded, current, capture::generation)
        val completion = sequence.run(body)
        record("end", guardActive = sequence.contactOpen)
        val result = if ((changed || geometryUnavailable) && completion.effect != "not_applied") completion.copy(
            status = "interrupted",
            code = if (completion.status == "completed") {
                if (geometryUnavailable) "INPUT_GEOMETRY_UNAVAILABLE" else "INPUT_GEOMETRY_CHANGED"
            } else completion.code,
            partial = true) else if (completion.effect == "not_applied" &&
                completion.code in setOf("INPUT_GEOMETRY_CHANGED", "INPUT_GEOMETRY_UNAVAILABLE"))
            completion.copy(status = "rejected") else completion
        facts.forEach { fact ->
            android.util.Log.i("ViloxTiming", JSONObject(evidence.toString()).put("event", "act_input_geometry")
                .put("phase", fact.phase).put("timeMs", fact.time).put("eventIndex", fact.index)
                .put("touchAction", fact.event?.action ?: JSONObject.NULL)
                .put("geometry", fact.geometry?.json() ?: JSONObject.NULL)
                .put("geometryErrorType", fact.errorType ?: JSONObject.NULL)
                .put("geometryGuardActive", fact.guardActive).put("contactOpen", fact.contactOpen)
                .put("cleanupConfirmed", sequence.cleanupConfirmed)
                .put("accepted", fact.accepted ?: JSONObject.NULL)
                .put("injectionErrorType", fact.injectionErrorType ?: JSONObject.NULL)
                .put("injectionErrorAt", fact.injectionErrorAt ?: JSONObject.NULL)
                .put("changedFromAdmission", fact.geometry?.let { it != expected } ?: JSONObject.NULL)
                .put("points", org.json.JSONArray(fact.event?.let { emitted ->
                    emitted.pointers.ifEmpty { listOf(TouchPoint(0, emitted.x, emitted.y)) }.map { point ->
                        JSONObject().put("id", point.id).put("x", point.x).put("y", point.y)
                    }
                } ?: emptyList<JSONObject>()))
                .put("admittedGeometry", expected.json()).put("effect", result.effect)
                .put("completionCode", result.code).put("targetConsumption", "unavailable").toString())
        }
        return if (downGuardRejected) result.copy(failureOrigin = InputFailureOrigin.DOWN_GUARD,
            exceptionType = downGuardExceptionType, preflightCode = downGuardPreflightCode) else result
    }

    private fun waitInputUntil(deadline: Long, checkpoint: () -> Unit) {
        while (true) {
            checkpoint()
            val remaining = deadline - SystemClock.uptimeMillis()
            if (remaining <= 0) return
            SystemClock.sleep(minOf(10, remaining))
        }
    }

    // A multiline editor can consume the entire gesture even when AX marks
    // it non-scrollable. Start the parent swipe in a gap between its editors.
    private fun verticalScrollStart(
        target: ActTarget, frame: NativeCapture.ActFrame, box: TouchRect,
        x: Float, start: Float, down: Boolean,
    ): Float {
        val parent = target.ref ?: return start
        val editors = frame.targets.mapNotNull { (ref, node) ->
            if (!ref.startsWith("$parent/") || !node.isEditable || !node.isVisibleToUser) return@mapNotNull null
            val rect = android.graphics.Rect().also { node.getBoundsInScreen(it) }
            rect.takeIf { x >= it.left && x < it.right }
        }
        if (editors.none { start >= it.top && start < it.bottom }) return start

        val middle = (box.top + box.bottom) / 2
        var cursor = if (down) box.top else middle
        val end = if (down) middle else box.bottom
        var widest = 0
        var origin = start
        fun consider(limit: Int) {
            if (limit - cursor > widest) {
                widest = limit - cursor
                origin = cursor + widest / 2f
            }
        }
        for (rect in editors.sortedBy { it.top }) {
            consider(minOf(rect.top, end))
            cursor = maxOf(cursor, rect.bottom)
        }
        consider(end)
        return origin
    }

    // AX exposes clickable blockers, not every input receiver. Passing this
    // guard cannot prove target consumption: raw pointerInput and custom
    // dispatch consumers may have no distinguishing AX facts.
    private fun requireNodeHit(target: ActTarget, frame: NativeCapture.ActFrame, point: Pair<Float, Float>) {
        val ref = target.ref ?: return
        val path = ref.substringAfter(':').split('/')
        for ((otherRef, node) in frame.targets) {
            if (otherRef == ref || !node.isClickable || !node.isVisibleToUser) continue
            val other = otherRef.substringAfter(':').split('/')
            var common = 0
            while (common < minOf(path.size, other.size) && path[common] == other[common]) common++
            if (common == other.size) continue // An ancestor receives its own descendant's tap.
            val box = android.graphics.Rect().also { node.getBoundsInScreen(it) }
            if (!box.contains(point.first.toInt(), point.second.toInt())) continue
            // A directional swipe belongs to its declared native scroll
            // container; a clickable descendant is normal scroll content.
            if (common == path.size) {
                if (target.allowDescendantHit) continue
                throw NativeActAbort("TARGET_COVERED")
            }
            val selectedBranch = frame.targets["act:" + path.take(common + 1).joinToString("/")] ?: throw NativeActAbort("TARGET_FACT_UNAVAILABLE")
            val otherBranch = frame.targets["act:" + other.take(common + 1).joinToString("/")] ?: throw NativeActAbort("TARGET_FACT_UNAVAILABLE")
            if (otherBranch.drawingOrder >= selectedBranch.drawingOrder) throw NativeActAbort("TARGET_COVERED")
        }
    }

    fun capabilities(): JSONObject {
        val result = JSONObject()
        for (operation in listOf("observe", "tap", "longPress", "doubleTap", "type", "key", "swipe", "gesture", "drag", "pinch", "background", "launch", "terminate")) {
            val support = nativeOperationSupport(operation, Build.VERSION.SDK_INT)
            val capability = JSONObject().put("operation", operation).put("status", support.status)
                .put("protocolVersion", PROTOCOL_VERSION).put("certaintyMode", "native_rpc")
                .put("basis", support.basis)
            if (operation == "key") capability.put("supportedKeys", org.json.JSONArray(listOf("Enter", "Backspace", "Escape", "Back")))
            result.put(operation, capability)
        }
        result.put("act", JSONObject().put("operation", "act").put("status", "available")
            .put("protocolVersion", PROTOCOL_VERSION).put("certaintyMode", "native_rpc")
            .put("basis", "Device-side portable exact/contains selectors; capture-local nodeId and RE2 regex unsupported. Pointer actions require API 30 and validate window touch regions and clickable blockers exposed by AX. Native selectors compare target identity, facts and safe geometry across samples, then refresh and hit-check the live target; window frame statistics are not a native-target prerequisite. Pure coordinates retain equal completed presentation timestamps. Pointer sequences retain capture rotation and dimensions, reject observed changes before the first dispatch, and report applied when any event was accepted by the OS. Equal sampled endpoints do not exclude an unobserved transient rotation. AX cannot prove raw pointerInput or custom dispatch consumers; completed input injection does not prove business target consumption. Text keys require native KeyCharacterMap encoding.")
            .put("actSupport", nativeActSupport(Build.VERSION.SDK_INT)))
        return result
    }
    // Pointer admission has already synchronized and validated the target.
    // Do not wait for a second animation after those coordinates are resolved.
    // The framework still synchronizes input transactions and waits for dispatch.
    // Android 12 added the animation option; API 30 only exposes two arguments.
    private val injectPointer = if (Build.VERSION.SDK_INT >= 31)
        UiAutomation::class.java.getMethod("injectInputEvent", InputEvent::class.java,
            Boolean::class.javaPrimitiveType, Boolean::class.javaPrimitiveType) else null
    private val sink = object : InputSink {
        override fun inject(event: NativeEvent): Boolean {
            if (event.kind == "key") {
                val action = if (event.action == "down") KeyEvent.ACTION_DOWN else KeyEvent.ACTION_UP
                val now=SystemClock.uptimeMillis()
                val key=KeyEvent(if(event.down>0)event.down else now,if(event.time>0)event.time else now,action,event.code,event.repeatCount,event.metaState,event.deviceId,event.scanCode,event.flags,event.source)
                return ui.injectInputEvent(key, true)
            }
            val action = when (event.action) {
                "down" -> MotionEvent.ACTION_DOWN
                "up" -> MotionEvent.ACTION_UP
                "cancel" -> MotionEvent.ACTION_CANCEL
                "move" -> MotionEvent.ACTION_MOVE
                "pointerDown" -> MotionEvent.ACTION_POINTER_DOWN or (event.actionIndex shl MotionEvent.ACTION_POINTER_INDEX_SHIFT)
                "pointerUp" -> MotionEvent.ACTION_POINTER_UP or (event.actionIndex shl MotionEvent.ACTION_POINTER_INDEX_SHIFT)
                else -> error("unknown owned touch event")
            }
            val points = event.pointers.ifEmpty { listOf(TouchPoint(0, event.x, event.y)) }
            val properties = points.map { point -> MotionEvent.PointerProperties().apply { id = point.id; toolType = MotionEvent.TOOL_TYPE_FINGER } }.toTypedArray()
            val coordinates = points.map { point -> MotionEvent.PointerCoords().apply { x = point.x; y = point.y; pressure = 1f; size = 1f } }.toTypedArray()
            val motion = MotionEvent.obtain(event.down, if (event.time > 0) event.time else SystemClock.uptimeMillis(), action, points.size, properties, coordinates, 0, 0, 1f, 1f, 0, 0, InputDevice.SOURCE_TOUCHSCREEN, 0)
            motion.source = InputDevice.SOURCE_TOUCHSCREEN
            val timing = pointerTiming
            val started = if (timing != null) SystemClock.uptimeMillis() else 0
            var accepted: Boolean? = null
            return try {
                try {
                    val result = if (injectPointer != null) injectPointer.invoke(ui, motion, true, false) as Boolean
                        else ui.injectInputEvent(motion, true)
                    accepted = result
                    result
                }
                catch (error: InvocationTargetException) { throw error.targetException }
            } finally {
                timing?.add(PointerTiming(event.action, motion.downTime, motion.eventTime,
                    started, SystemClock.uptimeMillis(), accepted))
                motion.recycle()
            }
        }
    }

    fun execute(command: JSONObject, task: ExecutionSession.Task): NativeExecutionReply = try {
        session.checkCurrent(task)
        executeOwned(command, task)
    } catch (_: ExecutionSession.Stopped) {
        session.finish(task, "rejected", "EXECUTION_SESSION_STOPPING")
    } catch (error: Exception) {
        android.util.Log.e("ViloxNative", "native execution interrupted: requestId=" +
            command.getString("requestId") + " sessionId=" + session.id +
            " operation=" + command.getString("operation"), error)
        val code = if (error is AppCommandCompletionUnavailable) "APP_COMMAND_COMPLETION_UNCONFIRMED"
            else "SDK_COMPLETION_UNAVAILABLE"
        session.finish(task, "failed", code, partial = true)
    }

    private fun executeAppCommand(command:JSONObject,admitted:ExecutionSession.Task):NativeExecutionReply {
        val operation=command.getString("operation")
        val params=command.getJSONObject("params")
        val app=params.getString("app")
        val args:List<String>
        try {
            require(app.isNotBlank()) { "App identity required" }
            args=if(operation=="terminate")appCommand.terminationArguments(app) else {
                val intent=requireNotNull(context.packageManager.getLaunchIntentForPackage(app)) { "App launcher unavailable" }
                require(intent.component?.packageName==app) { "App launcher identity changed" }
                val extra=params.optJSONObject("arguments")
                val values=mutableMapOf<String,String>()
                extra?.keys()?.forEach { key -> values[key]=extra.getString(key) }
                appCommand.launchArguments(intent,values)
            }
        } catch (_:Exception) { return session.finish(admitted,"rejected","App_command_preflight_failed") }
        val sequence=command.getString("sequence")
        var stream:java.io.InputStream?=null
        try {
            session.step(admitted) { stream=appCommand.start(sequence,operation,args);true }
        } catch (_:ExecutionSession.Stopped) { return session.finish(admitted,"rejected","EXECUTION_SESSION_STOPPING") }
        val result=appCommand.finish(requireNotNull(stream),sequence,operation)
        // The original command confirms ActivityManager accepted this intent.
        // First draw, foreground ownership and business readiness are separate
        // observations; a launch receipt does not assert any of them.
        val failure = if (result.exitCode != 0) "ActivityManager_completed_error" else null
        if (failure != null) {
            if (operation == "launch") result.logLaunchFailure(command.getString("requestId"), session.id, sequence, failure)
            return session.finish(admitted, "failed", failure, true)
        }
        if (operation == "launch") selectedApp = app
        return session.finish(admitted,"completed",if (operation == "launch") "ActivityManager_launch_accepted" else "ActivityManager_"+operation+"_completed")
    }

    private fun executeOwned(command: JSONObject, admitted: ExecutionSession.Task): NativeExecutionReply {
        val operation = command.getString("operation")
        val params = command.getJSONObject("params")
        if (operation in listOf("launch", "terminate")) return executeAppCommand(command,admitted)
        // Resolve selectors and encodings before any event. A rejection here has no native effect.
        val body: (InputSequence) -> Boolean
        var pointerGeometry: InputDisplayGeometry? = null
        var pointerEvidence: JSONObject? = null
        var appendNode: AccessibilityNodeInfo? = null
        var appendBaseline: String? = null
        var appendMaxTextLength = -1
        var appendProtected = false
        try {
            NativePreflight.stage(NativePreflight.Code.GEOMETRY) {
                capture.validate(command) { session.checkCurrent(admitted) }
            }
            if (operation in listOf("tap", "longPress", "doubleTap", "swipe", "gesture", "drag", "pinch")) {
                pointerGeometry = capture.pointerGeometry(command)
                pointerEvidence = capture.pointerEvidence(command).put("sessionId", session.id)
                    .put("requestId", command.getString("requestId")).put("sequence", command.getString("sequence"))
                    .put("kind", operation)
            }
            body = when (operation) {
                "tap", "longPress", "doubleTap" -> {
                    val point = NativePreflight.stage(NativePreflight.Code.TARGET_POINT) { capture.point(params, command) }
                    val hold = if (operation == "longPress") params.getLong("durationMs") else 0L
                    val execute: (InputSequence) -> Boolean = { sequence ->
                        pointerPress(sequence, point.first, point.second, operation == "doubleTap", hold,
                            SystemClock::uptimeMillis, cadence = { pressCadence?.add(it) }) { duration ->
                            waitInputUntil(SystemClock.uptimeMillis() + duration) { session.checkCurrent(admitted) }
                        }
                    }
                    execute
                }
                "type" -> {
                    val target = NativePreflight.stage(NativePreflight.Code.EDITABLE_TARGET) { capture.editableTarget(params, command) }
                    val semantics = AccessibilityNodeInfoCompat.wrap(target)
                    val replace = params.optBoolean("replace", false)
                    val original = TextEdit.exposedValue(target.text?.toString(), target.isEditable, semantics.isShowingHintText)
                    val text = NativePreflight.stage(NativePreflight.Code.TEXT_VALUE) {
                        if (replace) TextEdit.value(true, original, params.getString("text"), target.isPassword)
                        else {
                            require(!target.isPassword) { "protected field append unsupported; use replace" }
                            params.getString("text")
                        }
                    }
                    if (!replace && params.getString("text").isNotEmpty()) {
                        appendNode = target
                        appendBaseline = original
                        appendMaxTextLength = target.maxTextLength
                        appendProtected = target.isPassword
                    }
                    val execute: (InputSequence) -> Boolean = { sequence ->
                        sequence.verify {
                            // AccessibilityNodeInfo remains bound to the original native node;
                            // keyboard-driven layout changes never become a fresh selector lookup.
                            target.refresh() && target.isEditable && target.isEnabled &&
                                target.isVisibleToUser && appFocus.current { session.checkCurrent(admitted) } == params.getString("app") &&
                                (target.isPassword || TextEdit.exposedValue(target.text?.toString(), target.isEditable, semantics.isShowingHintText) == original)
                        } && (target.isFocused || sequence.perform {
                            target.performAction(AccessibilityNodeInfo.ACTION_FOCUS)
                        }) && sequence.verify {
                            // Focus the same native handle so a following Enter addresses this editor.
                            target.refresh() && target.isFocused
                        } && sequence.perform {
                            TextInput.perform(context, target, text, replace, original.length)
                        } && (replace && sequence.verify {
                            // Password values remain on the wire.
                            target.isPassword || target.refresh() && TextEdit.exposedValue(target.text?.toString(), target.isEditable, semantics.isShowingHintText) == text
                        } || !replace)
                    }
                    execute
                }
                "key" -> {
                    val code = when (params.getString("key")) {
                        "Enter" -> KeyEvent.KEYCODE_ENTER
                        "Backspace" -> KeyEvent.KEYCODE_DEL
                        "Escape" -> KeyEvent.KEYCODE_ESCAPE
                        "Back" -> KeyEvent.KEYCODE_BACK
                        else -> return session.finish(admitted, "rejected", "key_unsupported")
                    }
                    val execute: (InputSequence) -> Boolean = { sequence -> sequence.send(NativeEvent("key", "down", code = code)) && sequence.send(NativeEvent("key", "up", code = code)) }
                    execute
                }
                "background" -> {
                    val duration = if (params.has("durationMs")) params.getLong("durationMs") else null
                    require(duration == null || duration in 0..10000)
                    val intent = if (duration != null) context.packageManager.getLaunchIntentForPackage(params.getString("app"))
                        ?.apply { flags = Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_REORDER_TO_FRONT or Intent.FLAG_ACTIVITY_SINGLE_TOP }
                        ?: error("existing App foreground intent unavailable") else null
                    val execute: (InputSequence) -> Boolean = { sequence ->
                        var background = ""
                        val home = sequence.send(NativeEvent("key", "down", code = KeyEvent.KEYCODE_HOME)) &&
                        sequence.send(NativeEvent("key", "up", code = KeyEvent.KEYCODE_HOME)) &&
                        sequence.verify {
                            background = awaitForeground(admitted) { it != params.getString("app") } ?: ""
                            background.isNotEmpty()
                        }
                        if (!home || duration == null) home else {
                            val deadline = SystemClock.uptimeMillis() + duration
                            while (SystemClock.uptimeMillis() < deadline) {
                                session.checkCurrent(admitted)
                                SystemClock.sleep(minOf(50, deadline - SystemClock.uptimeMillis()).coerceAtLeast(1))
                            }
                            var stream:java.io.InputStream?=null
                            val args=appCommand.launchArguments(intent!!)
                            val submitted=sequence.verify { appFocus.current { session.checkCurrent(admitted) } == background } && sequence.perform {
                                stream=appCommand.start(command.getString("sequence"),"resume",args)
                                true
                            }
                            if (!submitted) false else {
                                val result=appCommand.finish(requireNotNull(stream),command.getString("sequence"),"resume")
                                sequence.verify { result.launchAccepted } && sequence.verify { awaitForeground(admitted) { it == params.getString("app") } != null }
                            }
                        }
                    }
                    execute
                }
                "swipe", "gesture", "drag" -> {
                    val from = params.getJSONArray("from")
                    val to = params.getJSONArray("to")
                    val duration = params.optLong("durationMs",NativeIdentity.gestureDurationMs)
                    val origin = from.getDouble(0).toFloat() to from.getDouble(1).toFloat()
                    val target = to.getDouble(0).toFloat() to to.getDouble(1).toFloat()
                    val execute: (InputSequence) -> Boolean = { sequence ->
                        val down = SystemClock.uptimeMillis()
                        var success = sequence.send(NativeEvent("touch", "down", x = origin.first, y = origin.second, down = down))
                        if (success && operation == "drag") waitInputUntil(SystemClock.uptimeMillis() + ViewConfiguration.getLongPressTimeout() + 50) { session.checkCurrent(admitted) }
                        val movementStart = if (operation == "drag") SystemClock.uptimeMillis() else down
                        for (index in 1..10) {
                            if (!success) break
                            waitInputUntil(movementStart + duration * index / 10) { session.checkCurrent(admitted) }
                            val fraction = index / 10f
                            success = sequence.send(NativeEvent("touch", "move", x = origin.first + (target.first - origin.first) * fraction, y = origin.second + (target.second - origin.second) * fraction, down = down))
                        }
                        success && sequence.send(NativeEvent("touch", "up", x = target.first, y = target.second, down = down))
                    }
                    execute
                }
                "pinch" -> {
                    val box = capture.pinchBounds(params, command)
                    val center = params.optJSONArray("center")
                    val cx = center?.getDouble(0)?.toFloat() ?: (box[0] + box[2]) / 2f
                    val cy = center?.getDouble(1)?.toFloat() ?: (box[1] + box[3]) / 2f
                    val scale = params.getDouble("scale").toFloat()
                    require(scale.isFinite() && scale in 0.2f..5f)
                    // Use the actual captured target's available span. A fixed
                    // screen percentage can stay below Android's scale slop.
                    val radius = minOf(cx - box[0] - 1, box[2] - cx - 1) / maxOf(1f, scale)
                    require(radius >= 2) { "pinch span outside capture" }
                    val duration = params.optLong("durationMs", 400)
                    fun points(fraction: Float): List<TouchPoint> {
                        val r = radius * (1 + (scale - 1) * fraction)
                        return listOf(TouchPoint(0, cx - r, cy), TouchPoint(1, cx + r, cy))
                    }
                    val execute: (InputSequence) -> Boolean = { sequence ->
                        val down = SystemClock.uptimeMillis()
                        var success = sequence.send(NativeEvent("touch", "down", down = down, pointers = points(0f).take(1))) &&
                            sequence.send(NativeEvent("touch", "pointerDown", down = down, pointers = points(0f), actionIndex = 1))
                        for (index in 1..10) {
                            if (!success) break
                            waitInputUntil(down + duration * index / 10) { session.checkCurrent(admitted) }
                            success = sequence.send(NativeEvent("touch", "move", down = down, pointers = points(index / 10f)))
                        }
                        success && sequence.send(NativeEvent("touch", "pointerUp", down = down, pointers = points(1f), actionIndex = 1)) &&
                            sequence.send(NativeEvent("touch", "up", down = down, pointers = points(1f).take(1)))
                    }
                    execute
                }
                else -> return session.finish(admitted, "rejected", "operation_unsupported")
            }
        } catch (error: Exception) { return session.finish(admitted, "rejected", NativePreflight.terminalBasis(error)) }
        val current = { session.checkCurrent(admitted) }
        val completion = pointerGeometry?.let { runPointerInput(it, requireNotNull(pointerEvidence), current,
            { capture.validate(command, current) }, body,
            checkFirstContact = operation in setOf("tap", "longPress", "doubleTap"),
            checkLaterContacts = operation != "doubleTap") }
            ?: InputSequence(sink, current, capture::generation).run(body)
        var readback: AppendReadback? = null
        if (appendNode != null) {
            readback = capture.readAppendResult(appendNode!!, completion, appendMaxTextLength, appendProtected,
                appendBaseline, checkNotNull(admitted.deadlineMs), current)
            android.util.Log.i("ViloxTiming", JSONObject()
                .put("event", "act_text_input")
                .put("requestId", command.getString("requestId"))
                .put("sessionId", session.id)
                .put("sequence", command.getString("sequence"))
                .put("transport", "paste")
                .put("beforeLength", appendBaseline?.length ?: JSONObject.NULL)
                .put("afterLength", readback.after?.length ?: JSONObject.NULL)
                .put("actionTextLength", params.getString("text").length)
                .put("refresh", readback.refresh)
                .put("readbackErrorType", readback.readbackErrorType ?: JSONObject.NULL)
                .put("atTextLimit", readback.atTextLimit)
                .put("readbackSamples", readback.samples)
                .toString())
        }
        val outcome = executeCompletionOutcome(completion, appendNode != null, readback?.after, appendBaseline,
            atTextLimit = readback?.atTextLimit == true)
        return session.finish(admitted, outcome.status, outcome.code, outcome.partial)
    }

    private fun awaitForeground(task: ExecutionSession.Task, accepts: (String) -> Boolean): String? {
        do {
            session.checkCurrent(task)
            val app = appFocus.current { session.checkCurrent(task) }
            session.checkCurrent(task)
            if (app != null && accepts(app)) return app
            SystemClock.sleep(minOf(50, session.remainingMillis(task)))
        } while (true)
    }
}
