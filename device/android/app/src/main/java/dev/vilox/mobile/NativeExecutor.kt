package dev.vilox.mobile

import android.app.UiAutomation
import android.content.Context
import android.content.Intent
import android.os.Build
import android.os.SystemClock
import android.os.Bundle
import android.view.InputDevice
import android.view.InputEvent
import android.view.KeyEvent
import android.view.MotionEvent
import android.view.ViewConfiguration
import android.view.accessibility.AccessibilityNodeInfo
import androidx.core.view.accessibility.AccessibilityNodeInfoCompat
import java.lang.reflect.InvocationTargetException
import org.json.JSONObject
import dev.vilox.mobile.protocol.NativeExecutionReply
import dev.vilox.mobile.protocol.PROTOCOL_VERSION

internal data class NativeOperationSupport(val status: String, val basis: String)

internal fun nativeOperationSupport(operation: String, sdk: Int): NativeOperationSupport {
    if (sdk < 30 && operation in listOf("tap", "swipe", "gesture", "drag", "pinch"))
        return NativeOperationSupport("unsupported", "Android API $sdk does not expose the exact owned window touch region required for pointer input")
    return NativeOperationSupport("available", "UiAutomation exposes this operation; completion is returned by the current RPC")
}

/** Operation selection is separate from capture and from the owned event sequence. */
internal class NativeExecutor(private val ui: UiAutomation, private val session: ExecutionSession, private val allowed: List<String>, private val context: Context, private val userId: Int, commandScript: String) {
    private val capture = NativeCapture(ui, session) {
        android.graphics.Point().also {
            @Suppress("DEPRECATION")
            (context.getSystemService(Context.WINDOW_SERVICE) as android.view.WindowManager).defaultDisplay.getRealSize(it)
        }
    }
    private val appCommand = AppCommand(ui, commandScript, userId)
    @Suppress("DEPRECATION")
    private val appFocus = AppFocus(ui, userId,
        (context.getSystemService(Context.WINDOW_SERVICE) as android.view.WindowManager).defaultDisplay.displayId,
        Build.VERSION.SDK_INT)

    init {
        require(allowed.isNotEmpty()) { "explicit native App scope required" }
        require(userId >= 0) { "explicit Android user required" }
    }
    fun observe(projection: String, current: () -> Unit): JSONObject = capture.observe(projection, current)
    fun candidate(current: () -> Unit): JSONObject = capture.candidate(current)
    @Suppress("DEPRECATION")
    fun appContext(expectedSessionId: String, current: () -> Unit = {}): JSONObject {
        current()
        require(expectedSessionId == session.id) { "execution session changed" }
        val app = appFocus.current(current)?.takeIf { it in allowed } ?: "unknown"
        current()
        return JSONObject().put("deviceId", session.deviceId).put("sessionId", session.id).put("appContext", app)
    }
    fun close() = capture.close()

    fun capabilities(): JSONObject {
        val result = JSONObject()
        for (operation in listOf("observe", "tap", "type", "key", "swipe", "gesture", "drag", "pinch", "background", "launch", "terminate")) {
            val support = nativeOperationSupport(operation, Build.VERSION.SDK_INT)
            val capability = JSONObject().put("operation", operation).put("status", support.status)
                .put("protocolVersion", PROTOCOL_VERSION).put("certaintyMode", "native_rpc")
                .put("basis", support.basis)
            if (operation == "key") capability.put("supportedKeys", org.json.JSONArray(listOf("Enter", "Backspace", "Escape", "Back")))
            result.put(operation, capability)
        }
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
            val motion = MotionEvent.obtain(event.down, SystemClock.uptimeMillis(), action, points.size, properties, coordinates, 0, 0, 1f, 1f, 0, 0, InputDevice.SOURCE_TOUCHSCREEN, 0)
            motion.source = InputDevice.SOURCE_TOUCHSCREEN
            return try {
                try {
                    if (injectPointer != null) injectPointer.invoke(ui, motion, true, false) as Boolean
                    else ui.injectInputEvent(motion, true)
                }
                catch (error: InvocationTargetException) { throw error.targetException }
            } finally { motion.recycle() }
        }
    }

    fun execute(command: JSONObject, task: ExecutionSession.Task): NativeExecutionReply = try {
        executeOwned(command, task)
    } catch (_: ExecutionSession.Stopped) {
        session.finish(task, "rejected", "EXECUTION_SESSION_STOPPING")
    } catch (error: Exception) {
        android.util.Log.e("ViloxNative", "native execution interrupted: requestId=" +
            command.getString("requestId") + " sessionId=" + session.id +
            " operation=" + command.getString("operation"), error)
        session.finish(task, "interrupted", "SDK_COMPLETION_UNAVAILABLE", partial = true)
    }

    private fun executeAppCommand(command:JSONObject,admitted:ExecutionSession.Task):NativeExecutionReply {
        val operation=command.getString("operation")
        val params=command.getJSONObject("params")
        val app=params.getString("app")
        val args:List<String>
        try {
            require(app in allowed) { "App outside explicit scope" }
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
        if(result.exitCode!=0) return session.finish(admitted,"failed","ActivityManager_completed_error",true)
        if(operation=="launch") {
            if(!result.launched) return session.finish(admitted,"failed","ActivityManager_launch_status_unconfirmed",true)
            val foreground=try { awaitForeground(admitted) { it==app }!=null } catch (_:Exception) { false }
            if(!foreground) return session.finish(admitted,"failed","ActivityManager_completed_foreground_unconfirmed",true)
        }
        return session.finish(admitted,"completed","ActivityManager_"+operation+"_completed")
    }

    private fun executeOwned(command: JSONObject, admitted: ExecutionSession.Task): NativeExecutionReply {
        val operation = command.getString("operation")
        val params = command.getJSONObject("params")
        if (operation in listOf("launch", "terminate")) return executeAppCommand(command,admitted)
        // Resolve selectors and encodings before any event. A rejection here has no native effect.
        val body: (InputSequence) -> Boolean
        try {
            NativePreflight.stage(NativePreflight.Code.GEOMETRY) {
                capture.validate(command, allowed) { session.checkCurrent(admitted) }
            }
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
                    val replace = params.optBoolean("replace", false)
                    val original = TextEdit.exposedValue(target.text?.toString(), target.isEditable, semantics.isShowingHintText)
                    val text = NativePreflight.stage(NativePreflight.Code.TEXT_VALUE) { TextEdit.value(replace, original, params.getString("text"), target.isPassword) }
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
                            // SET_TEXT alone leaves keyboard input on the previous control.
                            // Focus the same native handle so a following Enter addresses this editor.
                            target.refresh() && target.isFocused
                        } && sequence.perform {
                            target.performAction(AccessibilityNodeInfo.ACTION_SET_TEXT,
                                Bundle().apply { putCharSequence(AccessibilityNodeInfo.ACTION_ARGUMENT_SET_TEXT_CHARSEQUENCE, text) })
                        } && sequence.verify {
                            // Native ACTION_SET_TEXT supports Unicode and empty strings without
                            // IME encoding or caret guessing. Password values remain on the wire.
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
                                sequence.verify { result.launched } && sequence.verify { awaitForeground(admitted) { it == params.getString("app") } != null }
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
                else -> return session.finish(admitted, "rejected", "operation_unsupported")
            }
        } catch (error: Exception) { return session.finish(admitted, "rejected", NativePreflight.terminalBasis(error)) }
        val completion = InputSequence(sink) { session.checkCurrent(admitted) }.run(body)
        return session.finish(admitted, completion.status, completion.code, completion.partial)
    }

    private fun awaitForeground(task: ExecutionSession.Task, accepts: (String) -> Boolean): String? {
        val deadline = SystemClock.uptimeMillis() + 3000
        do {
            session.checkCurrent(task)
            val app = appFocus.current { session.checkCurrent(task) }
            if (app != null && accepts(app)) return app
            val remaining = deadline - SystemClock.uptimeMillis()
            if (remaining <= 0) return null
            SystemClock.sleep(minOf(50, remaining))
        } while (true)
    }
}
