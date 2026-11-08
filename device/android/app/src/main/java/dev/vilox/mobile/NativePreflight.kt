package dev.vilox.mobile

/** Fixed diagnostic codes only; native exceptions may contain entered text. */
internal object NativePreflight {
    enum class Code {
        APP_OUT_OF_SCOPE, GEOMETRY, EDITABLE_TARGET, TARGET_POINT, TEXT_VALUE,
        SELECTOR_NOT_UNIQUE, TARGET_NOT_ENABLED, TARGET_NOT_VISIBLE,
        TARGET_HANDLE_MISSING, TARGET_HANDLE_EXPIRED, TARGET_NOT_EDITABLE,
        TARGET_APP_CHANGED, TEXT_ACTION_UNSUPPORTED, TARGET_STATE_CHANGED,
        TARGET_ID_CHANGED, TARGET_TEXT_CHANGED, TARGET_CLASS_CHANGED,
        TARGET_BOUNDS_CHANGED, TARGET_INPUT_PROTECTION_CHANGED, TARGET_ENABLED_CHANGED,
        TARGET_CLICKABLE_CHANGED, TARGET_VISIBLE_CHANGED, TARGET_CHECKED_CHANGED,
        CAPTURE_FRAME_INVALID, APP_CONTEXT_CHANGED, VIEWPORT_CHANGED, SESSION_CHANGED,
        TARGET_WINDOW_CHANGED, TOUCH_WINDOWS_CHANGED, OWNED_TOUCH_REGION_UNAVAILABLE,
        INPUT_DISPLAY_UNAVAILABLE, GESTURE_START_COVERED, GESTURE_END_COVERED, GESTURE_PATH_COVERED,
        VISUAL_GUARD_INVALID, VISUAL_GUARD_CHANGED
    }

    class Rejected(val code: Code) : IllegalStateException(code.name)

    fun require(condition: Boolean, code: Code) {
        if (!condition) throw Rejected(code)
    }

    fun <T> stage(code: Code, work: () -> T): T = try { work() }
    catch (error: Rejected) { throw error }
    catch (_: Exception) { throw Rejected(code) }

    // Compare exactly the facts already required by native final validation.
    // The caller supplies values; none of those values enters the diagnostic.
    fun mismatch(before: (String) -> String?, after: (String) -> String?, fields: Set<String>?): Code? {
        val required = fields?.plus(setOf("id", "class", "package", "bounds", "inputProtection", "enabled", "clickable", "visible", "editable"))
        for ((field, code) in listOf(
            "id" to Code.TARGET_ID_CHANGED, "text" to Code.TARGET_TEXT_CHANGED,
            "class" to Code.TARGET_CLASS_CHANGED, "bounds" to Code.TARGET_BOUNDS_CHANGED,
            "package" to Code.TARGET_APP_CHANGED,
            "inputProtection" to Code.TARGET_INPUT_PROTECTION_CHANGED, "enabled" to Code.TARGET_ENABLED_CHANGED,
            "clickable" to Code.TARGET_CLICKABLE_CHANGED, "visible" to Code.TARGET_VISIBLE_CHANGED,
            "checked" to Code.TARGET_CHECKED_CHANGED,
            "label" to Code.TARGET_STATE_CHANGED, "placeholder" to Code.TARGET_STATE_CHANGED,
            "hint" to Code.TARGET_STATE_CHANGED, "role" to Code.TARGET_STATE_CHANGED, "focused" to Code.TARGET_STATE_CHANGED,
            "selected" to Code.TARGET_STATE_CHANGED, "editable" to Code.TARGET_STATE_CHANGED,
            "scrollable" to Code.TARGET_STATE_CHANGED
        )) if ((required == null || field in required) && before(field) != after(field)) return code
        return null
    }

    fun terminalBasis(error: Exception): String {
        val code = (error as? Rejected)?.code
        // A locator may re-resolve these stale facts only because this rejection
        // precedes every SDK input. Session, scope and unsupported failures are final.
        if (code in setOf(Code.TARGET_HANDLE_EXPIRED, Code.TARGET_STATE_CHANGED,
                Code.TARGET_ID_CHANGED, Code.TARGET_TEXT_CHANGED, Code.TARGET_CLASS_CHANGED,
                Code.TARGET_BOUNDS_CHANGED, Code.TARGET_ENABLED_CHANGED, Code.TARGET_CLICKABLE_CHANGED,
                Code.TARGET_VISIBLE_CHANGED, Code.TARGET_CHECKED_CHANGED, Code.TARGET_WINDOW_CHANGED,
                Code.TOUCH_WINDOWS_CHANGED, Code.VIEWPORT_CHANGED)) return "NATIVE_TARGET_CHANGED"
        return "operation_preflight_rejected" + (code?.let { ":" + it.name.lowercase() } ?: "")
    }

    // Text assignment is bound to the retained native handle. Pointer geometry,
    // keyboard focus and clickability are not conditions for ACTION_SET_TEXT.
    fun editableMismatch(before: (String) -> String?, after: (String) -> String?, fields: Set<String>?): Code? {
        val required = (fields ?: setOf("text")) + setOf("id", "class", "package", "inputProtection", "enabled", "visible", "editable")
        for ((field, code) in listOf(
            "id" to Code.TARGET_ID_CHANGED, "text" to Code.TARGET_TEXT_CHANGED,
            "class" to Code.TARGET_CLASS_CHANGED, "inputProtection" to Code.TARGET_INPUT_PROTECTION_CHANGED,
            "bounds" to Code.TARGET_BOUNDS_CHANGED,
            "package" to Code.TARGET_APP_CHANGED,
            "enabled" to Code.TARGET_ENABLED_CHANGED, "visible" to Code.TARGET_VISIBLE_CHANGED,
            "editable" to Code.TARGET_NOT_EDITABLE,
            "clickable" to Code.TARGET_CLICKABLE_CHANGED, "checked" to Code.TARGET_CHECKED_CHANGED,
            "label" to Code.TARGET_STATE_CHANGED, "placeholder" to Code.TARGET_STATE_CHANGED,
            "hint" to Code.TARGET_STATE_CHANGED, "role" to Code.TARGET_STATE_CHANGED,
            "focused" to Code.TARGET_STATE_CHANGED, "selected" to Code.TARGET_STATE_CHANGED,
            "scrollable" to Code.TARGET_STATE_CHANGED,
        )) if (field in required && before(field) != after(field)) return code
        return null
    }
}
