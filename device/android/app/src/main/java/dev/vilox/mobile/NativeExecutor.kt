package dev.vilox.mobile

import android.app.UiAutomation
import android.content.Context
import android.content.Intent
import android.os.Build
import android.os.SystemClock
import android.os.Bundle
import android.view.InputDevice
import android.view.KeyEvent
import android.view.MotionEvent
import android.view.ViewConfiguration
import android.view.accessibility.AccessibilityNodeInfo
import androidx.core.view.accessibility.AccessibilityNodeInfoCompat
import org.json.JSONObject

internal data class NativeOperationSupport(val status: String, val basis: String)

internal fun nativeOperationSupport(operation: String, sdk: Int): NativeOperationSupport {
    if (sdk < 30 && operation in listOf("tap", "type", "swipe", "gesture", "drag", "pinch"))
        return NativeOperationSupport("unsupported", "Android API $sdk does not expose the exact owned window touch region required for pointer input")
    return NativeOperationSupport("available", "UiAutomation executor exposes this operation; each input requires its own durable terminal receipt")
}

/** Operation selection is separate from capture and from the owned event sequence. */
class NativeExecutor(private val ui: UiAutomation, private val journal: Journal, private val allowed: List<String>, private val context: Context, private val userId: Int) {
    private val capture = NativeCapture(ui, journal)
    private val lane = Any()
    private var busy = false
    init {
        require(allowed.isNotEmpty()) { "explicit native App scope required" }
        require(userId >= 0) { "explicit Android user required" }
    }
    fun observe(): JSONObject {
        synchronized(lane) { check(!busy) { "native operation active; settled capture unavailable" }; busy = true }
        return try { capture.observe() } finally { synchronized(lane) { busy = false } }
    }
    fun candidate(): JSONObject {
        synchronized(lane) { check(!busy) { "native operation active; readiness unavailable" }; busy = true }
        return try {
            capture.candidate {
                android.graphics.Point().also {
                    @Suppress("DEPRECATION")
                    (context.getSystemService(Context.WINDOW_SERVICE) as android.view.WindowManager).defaultDisplay.getRealSize(it)
                }
            }
        } finally { synchronized(lane) { busy = false } }
    }
    @Suppress("DEPRECATION")
    fun appContext(epoch: String): JSONObject {
        synchronized(lane) { check(!busy) { "native operation active; App context unavailable" }; busy = true }
        return try {
            check(epoch == journal.epoch()) { "epoch changed" }
            val root = ui.rootInActiveWindow ?: error("active App unavailable")
            val app = try {
                check(root.refresh()) { "active App unavailable" }
                root.packageName?.toString() ?: error("active App unavailable")
            } finally { root.recycle() }
            check(app in allowed && epoch == journal.epoch()) { "App context changed" }
            JSONObject().put("deviceId", journal.deviceId).put("controllerBinding", journal.controller)
                .put("providerInstance", journal.providerInstance).put("journalInstanceId", journal.journalInstance)
                .put("epoch", epoch).put("appContext", app)
        } finally { synchronized(lane) { busy = false } }
    }
    fun capabilities(): JSONObject {
        val result = JSONObject()
        for (operation in listOf("tap", "type", "key", "swipe", "gesture", "drag", "pinch", "background")) {
            val support = nativeOperationSupport(operation, Build.VERSION.SDK_INT)
            val capability = JSONObject().put("operation", operation).put("status", support.status)
                .put("protocolVersion", "1.0.0").put("certaintyMode", "device_journal")
                .put("basis", support.basis)
            if (operation == "key") capability.put("supportedKeys", org.json.JSONArray(listOf("Enter", "Backspace", "Escape", "Back")))
            result.put(operation, capability)
        }
        return result
    }
    fun validateGeometry(command: JSONObject) = capture.validate(command, allowed)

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
            val motion = MotionEvent.obtain(event.down, SystemClock.uptimeMillis(), action, points.size, properties, coordinates, 0, 0, 1f, 1f, 0, 0, InputDevice.SOURCE_TOUCHSCREEN, 0)
            motion.source = InputDevice.SOURCE_TOUCHSCREEN
            return try { ui.injectInputEvent(motion, true) } finally { motion.recycle() }
        }
    }

    fun execute(command: JSONObject, admitted: JSONObject): JSONObject {
        synchronized(lane) {
            if (busy) return journal.finish(admitted, "rejected_before_effect", "native_lane_busy")
            busy = true
        }
        val result = try { executeOwned(command, admitted) }
        catch (_: Exception) { JSONObject(admitted.toString()).put("outcome", "unknown") }
        // An unknown completion cannot establish that a later capture is settled.
        if (result.optString("outcome") != "unknown") synchronized(lane) { busy = false }
        return result
    }

    private fun executeOwned(command: JSONObject, admitted: JSONObject): JSONObject {
        val operation = command.getString("operation")
        val params = command.getJSONObject("params")
        if (operation in listOf("launch", "terminate"))
            return journal.finish(admitted, "rejected_before_effect", "tool_receipt_required_for_app_lifecycle")
        // Resolve selectors and encodings before any event. A rejection here has no native effect.
        val body: (InputSequence) -> Boolean
        try {
            NativePreflight.stage(NativePreflight.Code.GEOMETRY) { validateGeometry(command) }
            body = when (operation) {
                "tap" -> {
                    val point = NativePreflight.stage(NativePreflight.Code.TARGET_POINT) { capture.point(params, command) }
                    val execute: (InputSequence) -> Boolean = { sequence ->
                        val down = SystemClock.uptimeMillis()
                        sequence.send(NativeEvent("touch", "down", x = point.first, y = point.second, down = down)) &&
                        sequence.send(NativeEvent("touch", "up", x = point.first, y = point.second, down = down))
                    }
                    execute
                }
                "type" -> {
                    val target = NativePreflight.stage(NativePreflight.Code.EDITABLE_TARGET) { capture.editableTarget(params, command) }
                    val semantics = AccessibilityNodeInfoCompat.wrap(target)
                    val point = NativePreflight.stage(NativePreflight.Code.TARGET_POINT) { capture.point(params, command) }
                    val replace = params.optBoolean("replace", false)
                    val original = TextEdit.exposedValue(target.text?.toString(), target.isEditable, semantics.isShowingHintText)
                    val text = NativePreflight.stage(NativePreflight.Code.TEXT_VALUE) { TextEdit.value(replace, original, params.getString("text"), target.isPassword) }
                    val execute: (InputSequence) -> Boolean = { sequence ->
                        val down = SystemClock.uptimeMillis()
                        sequence.send(NativeEvent("touch", "down", x = point.first, y = point.second, down = down)) &&
                        sequence.send(NativeEvent("touch", "up", x = point.first, y = point.second, down = down)) &&
                        sequence.verify {
                            // AccessibilityNodeInfo remains bound to the original native node;
                            // keyboard-driven layout changes never become a fresh selector lookup.
                            target.refresh() && target.isFocused && target.isEditable && target.isEnabled &&
                                target.isVisibleToUser && ui.withActiveAccessibilityRoot { it?.packageName?.toString() == params.getString("app") } &&
                                (target.isPassword || TextEdit.exposedValue(target.text?.toString(), target.isEditable, semantics.isShowingHintText) == original)
                        } && sequence.perform {
                            target.performAction(AccessibilityNodeInfo.ACTION_SET_TEXT,
                                Bundle().apply { putCharSequence(AccessibilityNodeInfo.ACTION_ARGUMENT_SET_TEXT_CHARSEQUENCE, text) })
                        } && sequence.verify {
                            // Native ACTION_SET_TEXT supports Unicode and empty strings independently
                            // of keyboard focus/caret. Password values remain entirely on the wire.
                            target.isPassword || target.refresh() && TextEdit.exposedValue(target.text?.toString(), target.isEditable, semantics.isShowingHintText) == text
                        }
                    }
                    execute
                }
                "key" -> {
                    val code = when (params.getString("key")) {
                        "Enter" -> KeyEvent.KEYCODE_ENTER
                        "Backspace" -> KeyEvent.KEYCODE_DEL
                        "Escape" -> KeyEvent.KEYCODE_ESCAPE
                        "Back" -> KeyEvent.KEYCODE_BACK
                        else -> return journal.finish(admitted, "rejected_before_effect", "key_unsupported")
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
                            background = awaitForeground(command) { it != params.getString("app") } ?: ""
                            background.isNotEmpty()
                        }
                        if (!home || duration == null) home else {
                            val deadline = SystemClock.uptimeMillis() + duration
                            while (SystemClock.uptimeMillis() < deadline) {
                                if (command.getString("epoch") != journal.epoch()) throw SequenceFenced()
                                SystemClock.sleep(minOf(50, deadline - SystemClock.uptimeMillis()).coerceAtLeast(1))
                            }
                            sequence.verify { ui.withActiveAccessibilityRoot { it?.packageName?.toString() == background } } && sequence.perform {
                                activateApp(ui, intent!!, userId)
                                true
                            } && sequence.verify { awaitForeground(command) { it == params.getString("app") } != null }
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
                        if (success && operation == "drag") SystemClock.sleep(ViewConfiguration.getLongPressTimeout().toLong() + 50)
                        for (index in 1..10) {
                            if (!success) break
                            SystemClock.sleep(duration / 10)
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
                            SystemClock.sleep(duration / 10)
                            success = sequence.send(NativeEvent("touch", "move", down = down, pointers = points(index / 10f)))
                        }
                        success && sequence.send(NativeEvent("touch", "pointerUp", down = down, pointers = points(1f), actionIndex = 1)) &&
                            sequence.send(NativeEvent("touch", "up", down = down, pointers = points(1f).take(1)))
                    }
                    execute
                }
                else -> return journal.finish(admitted, "rejected_before_effect", "operation_unsupported")
            }
        } catch (error: Exception) { return journal.finish(admitted, "rejected_before_effect", NativePreflight.terminalBasis(error)) }
        var terminal: JSONObject? = null
        val ledger = object : SequenceLedger {
            override fun dispatch(events: Int, activeContact: Boolean, action: () -> Boolean): Boolean =
                journal.dispatch(admitted, activeContact, events, action)
            override fun progress(events: Int, activeContact: Boolean) { journal.progress(admitted, activeContact, events) }
            override fun fenced(events: Int) {
                terminal = journal.finish(admitted, if (events == 0) "rejected_before_effect" else "native_settled_error",
                    "fence_rejected_before_next_sdk_call_and_original_contacts_closed", events > 0)
            }
            override fun settled(success: Boolean, events: Int) {
                terminal = journal.finish(admitted, if (success) "native_settled_ok" else "native_settled_error",
                    if (success) "all native calls returned, text readback matched where exposed, and original contacts/keys closed" else "native call or required readback reported failure; original contacts/keys closed", events > 0 && !success)
            }
        }
        InputSequence(sink, ledger).run(body)
        return terminal ?: JSONObject(admitted.toString()).put("outcome", "unknown")
    }

    private fun awaitForeground(command: JSONObject, accepts: (String) -> Boolean): String? {
        val deadline = SystemClock.uptimeMillis() + 3000
        do {
            if (command.getString("epoch") != journal.epoch()) throw SequenceFenced()
            val app = ui.withActiveAccessibilityRoot { it?.packageName?.toString() }
            if (app != null && accepts(app)) return app
            val remaining = deadline - SystemClock.uptimeMillis()
            if (remaining <= 0) return null
            SystemClock.sleep(minOf(50, remaining))
        } while (true)
    }
}
