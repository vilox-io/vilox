package dev.vilox.mobile

import org.junit.Assert.*
import org.junit.Test

class TextEditTest {
    @Test fun emptyEditorHintIsNotItsValueOrAppendPrefix() {
        val empty = TextEdit.exposedValue("Enter test text", true, true)
        assertEquals("", empty)
        assertEquals("typed", TextEdit.value(false, empty, "typed", false))
        assertEquals("actual", TextEdit.exposedValue("actual", true, false))
        assertEquals("label", TextEdit.exposedValue("label", false, true))
    }

    @Test fun replacementIgnoresOriginalAndClearsWithEmptyText() {
        assertEquals("新值👩🏽‍💻", TextEdit.value(true, "old value", "新值👩🏽‍💻", false))
        assertEquals("", TextEdit.value(true, "nonempty", "", false))
    }
    @Test fun appendPreservesEntireUnicodeValueRegardlessOfCaret() {
        assertEquals("前缀👩🏽‍💻e\u0301后缀", TextEdit.value(false, "前缀👩🏽‍💻e\u0301", "后缀", false))
    }
    @Test fun protectedReplacementDoesNotDependOnOSDisplayValue() {
        assertEquals("新密码🔑", TextEdit.value(true, "••••", "新密码🔑", true))
    }
    @Test fun protectedAppendCannotMistakeOSDisplayTextForOriginal() {
        assertThrows(IllegalArgumentException::class.java) { TextEdit.value(false, "••••", "x", true) }
        assertThrows(IllegalArgumentException::class.java) { TextEdit.value(false, "", "x", true) }
    }
}
