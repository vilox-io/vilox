package dev.vilox.mobile

import org.junit.Assert.*
import org.junit.Test

class AppFocusTest {
    private fun focus(app: String, user: Int = 0) = "  mCurrentFocus=Window{a u$user $app/$app.MainActivity}\n  mFocusedApp=ActivityRecord{b u$user $app/.MainActivity t4}\n"
    @Test fun focusedAppComesFromOneMatchingWindowAndActivity() {
        assertEquals("org.sample.reader", WindowFocus.app("Display: mDisplayId=0\n" + focus("org.sample.reader"), 0, 0, true))
        assertEquals("org.sample.reader", WindowFocus.app(focus("org.sample.reader"), 0, 0, false))
    }
    @Test fun displayAnnotationsDoNotChangeItsIdentity() {
        for (header in listOf("Display: mDisplayId=0 (organized)", "Display: mDisplayId=0 rootTasks=3")) {
            assertEquals(header, "org.sample.reader", WindowFocus.app(header + "\n" + focus("org.sample.reader"), 0, 0, true))
        }
        val multiple = "Display: mDisplayId=0 (organized)\n" + focus("org.sample.first") +
            "Display: mDisplayId=2 rootTasks=1\n" + focus("org.sample.second", 10)
        assertEquals("org.sample.second", WindowFocus.app(multiple, 10, 2, true))
    }
    @Test fun malformedDisplaySectionCannotInheritThePreviousDisplay() {
        for (header in listOf("Display: mDisplayId=0invalid", "Display: mDisplayId=other")) {
            val value = "Display: mDisplayId=0\n" + header + "\n" + focus("org.sample.reader")
            assertNull(header, WindowFocus.app(value, 0, 0, true))
        }
    }
    @Test fun displayAndUserAreExplicit() {
        val value = "Display: mDisplayId=0\n" + focus("org.sample.first") + "Display: mDisplayId=2\n" + focus("org.sample.second", 10)
        assertEquals("org.sample.first", WindowFocus.app(value, 0, 0, true))
        assertEquals("org.sample.second", WindowFocus.app(value, 10, 2, true))
        assertNull(WindowFocus.app(value, 0, 2, true))
        assertNull(WindowFocus.app(value, 0, 3, true))
        assertNull(WindowFocus.app(focus("org.sample.first"), 0, 2, false))
    }
    @Test fun missingConflictingDuplicateAndSystemDialogFactsNeverBecomeAnApp() {
        val base = "Display: mDisplayId=0\n" + focus("org.sample.reader")
        for (value in listOf("",focus("org.sample.reader"),base.replace("mFocusedApp=ActivityRecord{b u0 org.sample.reader/.MainActivity t4}","mFocusedApp=null"),base.replace("Window{a u0 org.sample.reader/","Window{a u0 com.android.permissioncontroller/"),base+focus("org.sample.reader"),base.replace("ActivityRecord{b u0","ActivityRecord{b u10"),base.substringBefore("mFocusedApp="))) {
            assertNull(value, WindowFocus.app(value,0,0,true))
        }
    }
}
