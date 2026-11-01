package dev.vilox.mobile

import org.junit.Assert.*
import org.junit.Test

class AppFocusTest {
    private fun focus(app: String, user: Int = 0, display: Int = 0) = focusDump(app, 24, user, display)
    private val base get() = "Display: mDisplayId=0\n" + focus("org.sample.reader")
    private val popup get() = base.replace("org.sample.reader/org.sample.reader.MainActivity}", "Pop-Up Window}")

    @Test fun focusedAppComesFromOneMatchingWindowAndActivity() {
        assertEquals("org.sample.reader", WindowFocus.app(base, 0, 0, true))
        assertEquals("org.sample.reader", WindowFocus.app(focus("org.sample.reader"), 0, 0, false))
    }
    @Test fun displayAnnotationsDoNotChangeItsIdentity() {
        for (header in listOf("Display: mDisplayId=0 (organized)", "Display: mDisplayId=0 rootTasks=3")) {
            assertEquals(header, "org.sample.reader", WindowFocus.app(header + "\n" + focus("org.sample.reader"), 0, 0, true))
        }
        val multiple = "Display: mDisplayId=0 (organized)\n" + focus("org.sample.first") +
            "Display: mDisplayId=2 rootTasks=1\n" + focus("org.sample.second", 10, 2)
        assertEquals("org.sample.second", WindowFocus.app(multiple, 10, 2, true))
    }
    @Test fun malformedDisplaySectionCannotInheritThePreviousDisplay() {
        for (header in listOf("Display: mDisplayId=0invalid", "Display: mDisplayId=other")) {
            val value = "Display: mDisplayId=0\n" + header + "\n" + focus("org.sample.reader")
            assertNull(header, WindowFocus.app(value, 0, 0, true))
        }
    }
    @Test fun displayAndUserAreExplicit() {
        val value = "Display: mDisplayId=0\n" + focus("org.sample.first") + "Display: mDisplayId=2\n" + focus("org.sample.second", 10, 2)
        assertEquals("org.sample.first", WindowFocus.app(value, 0, 0, true))
        assertEquals("org.sample.second", WindowFocus.app(value, 10, 2, true))
        assertNull(WindowFocus.app(value, 0, 2, true))
        assertNull(WindowFocus.app(value, 0, 3, true))
        assertNull(WindowFocus.app(focus("org.sample.first"), 0, 2, false))
    }
    @Test fun arbitraryPopupTitleResolvesFromFocusedWindowOwnerAndActivity() {
        assertEquals("org.sample.reader", WindowFocus.app(popup, 0, 0, true))
        assertEquals("org.sample.reader", WindowFocus.app(popup.replace("Pop-Up Window", "another.app/FakeActivity"), 0, 0, true))
        // Android's older AppWindowToken wraps the same ActivityRecord identity.
        val appToken = focus("org.sample.reader").replace("mActivityRecord=ActivityRecord{b u0 org.sample.reader/.MainActivity t4}",
            "mAppToken=AppWindowToken{c token=Token{d ActivityRecord{b u0 org.sample.reader/.MainActivity t4}}}")
        assertEquals("org.sample.reader", WindowFocus.app(appToken, 0, 0, false))
    }
    @Test fun popupCannotBorrowAnotherWindowsPackageOrActivity() {
        for (value in listOf(
            popup.replace("package=org.sample.reader", "package=com.android.permissioncontroller"),
            popup.replace("mActivityRecord=ActivityRecord{b", "mActivityRecord=ActivityRecord{c"),
            popup.replace("mActivityRecord=ActivityRecord{b u0", "mActivityRecord=ActivityRecord{b u10"),
            popup.replace("mOwnerUid=10149", "mOwnerUid=1010149"),
            popup.replace("mDisplayId=0 rootTaskId", "mDisplayId=2 rootTaskId"),
            popup.replace("Window #0 Window{a", "Window #0 Window{c"),
            popup.substringBefore("Window #0"),
            popup.replace("mToken=ActivityRecord{b u0 org.sample.reader/.MainActivity t4}", "mToken=WindowToken{c type=2038}")
                .replace("mActivityRecord=ActivityRecord{b u0 org.sample.reader/.MainActivity t4}", "mActivityRecord=null")
        )) assertNull(value, WindowFocus.app(value, 0, 0, true))
    }
    @Test fun duplicateOrConflictingWindowFactsAreRejected() {
        for (value in listOf(
            popup + popup.substringAfter("mFocusedApp=ActivityRecord{b u0 org.sample.reader/.MainActivity t4}\n"),
            popup.replace("mOwnerUid=10149", "mOwnerUid=10149 showForAllUsers=false package=org.sample.reader\n  mOwnerUid=10149"),
            popup.replace("mDisplayId=0 rootTaskId=4", "mDisplayId=0\n mDisplayId=0")
        )) assertNull(value, WindowFocus.app(value, 0, 0, true))
    }
    @Test fun missingConflictingDuplicateAndSystemDialogFactsNeverBecomeAnApp() {
        for (value in listOf(
            "", focus("org.sample.reader"),
            base.replace("mFocusedApp=ActivityRecord{b u0 org.sample.reader/.MainActivity t4}", "mFocusedApp=null"),
            base + focus("org.sample.reader"),
            base.replace("mFocusedApp=ActivityRecord{b u0", "mFocusedApp=ActivityRecord{b u10"),
            base.substringBefore("mFocusedApp="),
            base.replace("package=org.sample.reader", "package=com.android.permissioncontroller")
        )) assertNull(value, WindowFocus.app(value, 0, 0, true))
    }
    @Test fun fullDumpWindowSectionDoesNotBorrowDisplayFocusFromAnotherSection() {
        val full = "WINDOW MANAGER DISPLAY CONTENTS\n" + popup.substringBefore("Window #0") +
            "WINDOW MANAGER WINDOWS\n" + "Window #0" + popup.substringAfter("Window #0")
        assertEquals("org.sample.reader", WindowFocus.app(full, 0, 0, true))
        assertEquals("org.sample.reader", WindowFocus.app(full + "mCurrentFocus=Window{a u0 Pop-Up Window}\n", 0, 0, true))
    }
}
