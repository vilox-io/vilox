package dev.vilox.mobile

import org.junit.Assert.*
import org.junit.Test

class NativeSemanticsTest {
    @Test fun accessibleNamesUseDescriptionThenDisplayTextWithoutNamingInputValues() {
        assertEquals("Submit", NativeSemantics.label(null, "Submit", false, false, false))
        assertEquals("Send form", NativeSemantics.label("Send form", "Submit", false, false, false))
        assertEquals("", NativeSemantics.label("", "", false, false, false))
        assertNull(NativeSemantics.label(null, null, false, false, false))
        assertNull(NativeSemantics.label(null, "password", false, true, false))
        assertNull(NativeSemantics.label(null, "entered value", true, false, false))
        assertNull(NativeSemantics.label(null, "hint", false, false, true))
        assertEquals("Password", NativeSemantics.label("Password", "secret", true, true, false))
    }

    @Test fun declaredTypesHaveFiniteRolesAndCustomClassesStayGeneric() {
        assertEquals("button", NativeSemantics.role("android.widget.Button", false))
        assertEquals("textbox", NativeSemantics.role("custom.Editor", true))
        assertEquals("generic", NativeSemantics.role("custom.ButtonLike", false))
        assertEquals("generic", NativeSemantics.role("android.widget.TextView", false))
        assertNull(NativeSemantics.role("", false))
    }
}
