package dev.vilox.mobile

import org.junit.Assert.*
import org.junit.Test

class NativePreflightTest {
    private val captured = mapOf("id" to "vilox-input", "text" to "", "class" to "android.widget.EditText",
        "bounds" to "[20,100,300,150]", "inputProtection" to "public", "enabled" to "true",
        "clickable" to "true", "visible" to "true")

    @Test fun startupLayoutMovementIsDistinguishedFromUnsupportedTextReplacement() {
        val moved = captured + ("bounds" to "[20,110,300,160]")
        val mismatch = NativePreflight.mismatch(captured::get, moved::get, null)
        assertEquals(NativePreflight.Code.TARGET_BOUNDS_CHANGED, mismatch)
        val rejected = assertThrows(NativePreflight.Rejected::class.java) {
            NativePreflight.stage(NativePreflight.Code.EDITABLE_TARGET) {
                NativePreflight.require(mismatch == null, mismatch!!)
            }
        }
        assertEquals("NATIVE_TARGET_CHANGED", NativePreflight.terminalBasis(rejected))
        assertEquals("operation_preflight_rejected:text_action_unsupported",
            NativePreflight.terminalBasis(NativePreflight.Rejected(NativePreflight.Code.TEXT_ACTION_UNSUPPORTED)))
    }

    @Test fun textOrVisibilityChangeCannotPassTheExistingCapturedStateComparison() {
        assertNull(NativePreflight.mismatch(captured::get, captured::get, null))
        assertEquals(NativePreflight.Code.TARGET_TEXT_CHANGED,
            NativePreflight.mismatch(captured::get, (captured + ("text" to "changed"))::get, null))
        assertEquals(NativePreflight.Code.TARGET_VISIBLE_CHANGED,
            NativePreflight.mismatch(captured::get, (captured + ("visible" to "false"))::get, null))
        assertEquals(NativePreflight.Code.TARGET_CHECKED_CHANGED,
            NativePreflight.mismatch(captured::get, (captured + ("checked" to "false"))::get, null))
    }

    @Test fun nativeExceptionAndTargetValuesNeverEnterTheReceiptDiagnostic() {
        val secret = "private entered value"
        val rejected = assertThrows(NativePreflight.Rejected::class.java) {
            NativePreflight.stage(NativePreflight.Code.EDITABLE_TARGET) { error(secret) }
        }
        assertEquals("operation_preflight_rejected:editable_target", NativePreflight.terminalBasis(rejected))
        assertFalse(NativePreflight.terminalBasis(rejected).contains(secret))
        assertEquals("operation_preflight_rejected", NativePreflight.terminalBasis(IllegalArgumentException(secret)))
    }

    @Test fun logicalIdSelectionIgnoresUnrelatedTextButKeepsRequiredTargetFacts() {
        val updated = captured + ("text" to "updated caption")
        assertNull(NativePreflight.mismatch(captured::get, updated::get, setOf("id")))
        assertEquals(NativePreflight.Code.TARGET_TEXT_CHANGED,
            NativePreflight.mismatch(captured::get, updated::get, setOf("id", "text")))
        assertEquals(NativePreflight.Code.TARGET_BOUNDS_CHANGED,
            NativePreflight.mismatch(captured::get, (updated + ("bounds" to "[0,0,30,20]"))::get, setOf("id")))
    }

    @Test fun specificCaptureAndWindowRejectionsSurviveTheOuterGeometryBoundary() {
        for (code in listOf(NativePreflight.Code.CAPTURE_FRAME_INVALID, NativePreflight.Code.APP_CONTEXT_CHANGED,
            NativePreflight.Code.VIEWPORT_CHANGED, NativePreflight.Code.SESSION_CHANGED,
            NativePreflight.Code.TARGET_WINDOW_CHANGED, NativePreflight.Code.TOUCH_WINDOWS_CHANGED)) {
            val rejected = assertThrows(NativePreflight.Rejected::class.java) {
                NativePreflight.stage(NativePreflight.Code.GEOMETRY) {
                    NativePreflight.stage(code) { error("private entered value and endpoint") }
                }
            }
            assertEquals(code, rejected.code)
            val stale = code in listOf(NativePreflight.Code.VIEWPORT_CHANGED, NativePreflight.Code.TARGET_WINDOW_CHANGED, NativePreflight.Code.TOUCH_WINDOWS_CHANGED)
            assertEquals(if (stale) "NATIVE_TARGET_CHANGED" else "operation_preflight_rejected:${code.name.lowercase()}", NativePreflight.terminalBasis(rejected))
        }
    }

    @Test fun textAssignmentSurvivesKeyboardGeometryButRejectsChangedEditableFacts() {
        val live = captured + mapOf("bounds" to "[20,80,300,130]", "focused" to "true", "clickable" to "false")
        assertNull(NativePreflight.editableMismatch(captured::get, live::get, null))
        assertNull(NativePreflight.editableMismatch(captured::get, live::get, setOf("id")))
        assertEquals(NativePreflight.Code.TARGET_BOUNDS_CHANGED,
            NativePreflight.editableMismatch(captured::get, live::get, setOf("id", "bounds")))
        for ((field, value) in mapOf("id" to "other", "text" to "external edit", "class" to "other class",
            "inputProtection" to "protected", "enabled" to "false", "visible" to "false", "editable" to "false")) {
            assertNotNull(field, NativePreflight.editableMismatch(captured::get, (live + (field to value))::get, null))
        }
    }
}
