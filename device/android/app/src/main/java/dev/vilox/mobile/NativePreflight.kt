package dev.vilox.mobile

/** Fixed diagnostic codes only; native exceptions may contain entered text. */
internal object NativePreflight {
    enum class Code {
        APP_OUT_OF_SCOPE, GEOMETRY, EDITABLE_TARGET, TARGET_POINT, TEXT_VALUE,
        SELECTOR_NOT_UNIQUE, TARGET_NOT_ENABLED, TARGET_NOT_VISIBLE,
        TARGET_NOT_EDITABLE, TEXT_ACTION_UNSUPPORTED,
        CAPTURE_FRAME_INVALID, APP_CONTEXT_CHANGED, VIEWPORT_CHANGED,
        OWNED_TOUCH_REGION_UNAVAILABLE,
        INPUT_DISPLAY_UNAVAILABLE, GESTURE_START_COVERED, GESTURE_END_COVERED, GESTURE_PATH_COVERED
    }

    class Rejected(val code: Code) : IllegalStateException(code.name)

    fun require(condition: Boolean, code: Code) {
        if (!condition) throw Rejected(code)
    }

    fun <T> stage(code: Code, work: () -> T): T = try { work() }
    catch (error: Rejected) { throw error }
    catch (_: Exception) { throw Rejected(code) }

    fun terminalBasis(error: Exception): String = "operation_preflight_rejected" +
        ((error as? Rejected)?.let { ":" + it.code.name.lowercase() } ?: "")
}
