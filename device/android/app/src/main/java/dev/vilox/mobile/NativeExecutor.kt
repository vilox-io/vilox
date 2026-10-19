package dev.vilox.mobile

import android.app.UiAutomation
import android.os.SystemClock
import android.view.InputDevice
import android.view.KeyCharacterMap
import android.view.KeyEvent
import android.view.MotionEvent
import org.json.JSONObject

/** Operation selection is separate from capture and from the owned event sequence. */
class NativeExecutor(private val ui: UiAutomation, private val journal: Journal, private val allowed: List<String>) {
    private val capture = NativeCapture(ui, journal)
    init { require(allowed.isNotEmpty()) { "explicit native App scope required" } }
    fun observe() = capture.observe()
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
                else -> error("unknown owned touch event")
            }
            val motion = MotionEvent.obtain(event.down, SystemClock.uptimeMillis(), action, event.x, event.y, 0)
            motion.source = InputDevice.SOURCE_TOUCHSCREEN
            return try { ui.injectInputEvent(motion, true) } finally { motion.recycle() }
        }
    }

    fun execute(command: JSONObject, admitted: JSONObject): JSONObject {
        val operation = command.getString("operation")
        val params = command.getJSONObject("params")
        if (operation in listOf("launch", "terminate"))
            return journal.finish(admitted, "rejected_before_effect", "tool_receipt_required_for_app_lifecycle")
        // Resolve selectors and encodings before any event. A rejection here has no native effect.
        val body: (InputSequence) -> Boolean
        try {
            validateGeometry(command)
            body = when (operation) {
                "tap", "type" -> {
                    val point = capture.point(params, command)
                    val events = if (operation == "type")
                        KeyCharacterMap.load(KeyCharacterMap.VIRTUAL_KEYBOARD).getEvents(params.getString("text").toCharArray())
                            ?: return journal.finish(admitted, "rejected_before_effect", "text_encoding_unsupported")
                        else emptyArray()
                    val execute: (InputSequence) -> Boolean = { sequence ->
                        val down = SystemClock.uptimeMillis()
                        sequence.send(NativeEvent("touch", "down", x = point.first, y = point.second, down = down)) &&
                        sequence.send(NativeEvent("touch", "up", x = point.first, y = point.second, down = down)) &&
                        events.all { event -> sequence.send(NativeEvent("key", if (event.action == KeyEvent.ACTION_DOWN) "down" else "up", code = event.keyCode,down=event.downTime,time=event.eventTime,metaState=event.metaState,scanCode=event.scanCode,repeatCount=event.repeatCount,flags=event.flags,deviceId=event.deviceId,source=event.source)) }
                    }
                    execute
                }
                "key" -> {
                    val code = when (params.getString("key")) {
                        "Enter" -> KeyEvent.KEYCODE_ENTER
                        "Backspace" -> KeyEvent.KEYCODE_DEL
                        "Escape", "Back" -> KeyEvent.KEYCODE_BACK
                        else -> return journal.finish(admitted, "rejected_before_effect", "key_unsupported")
                    }
                    val execute: (InputSequence) -> Boolean = { sequence -> sequence.send(NativeEvent("key", "down", code = code)) && sequence.send(NativeEvent("key", "up", code = code)) }
                    execute
                }
                "swipe", "gesture" -> {
                    val from = params.getJSONArray("from")
                    val to = params.getJSONArray("to")
                    val duration = params.optLong("durationMs",NativeIdentity.gestureDurationMs)
                    val origin = from.getDouble(0).toFloat() to from.getDouble(1).toFloat()
                    val target = to.getDouble(0).toFloat() to to.getDouble(1).toFloat()
                    val execute: (InputSequence) -> Boolean = { sequence ->
                        val down = SystemClock.uptimeMillis()
                        var success = sequence.send(NativeEvent("touch", "down", x = origin.first, y = origin.second, down = down))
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
                else -> return journal.finish(admitted, "rejected_before_effect", "operation_unsupported")
            }
        } catch (_: Exception) { return journal.finish(admitted, "rejected_before_effect", "operation_preflight_rejected") }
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
                    "all UiAutomation calls returned and all original contacts/keys closed", events > 0 && !success)
            }
        }
        InputSequence(sink, ledger).run(body)
        return terminal ?: JSONObject(admitted.toString()).put("outcome", "unknown")
    }
}
