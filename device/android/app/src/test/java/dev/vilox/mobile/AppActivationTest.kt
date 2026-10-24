package dev.vilox.mobile

import android.app.UiAutomation
import android.content.Intent
import android.os.ParcelFileDescriptor
import org.junit.Assert.*
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.Implementation
import org.robolectric.annotation.Implements
import org.robolectric.shadows.ShadowInstrumentation
import org.robolectric.shadows.ShadowUiAutomation

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [24, 35], shadows = [AppActivationTest.Automation::class])
class AppActivationTest {
    @Before fun resetOutput() {
        Automation.output = "Status: ok\n"
        Automation.command = ""
        Automation.reader = null
    }

    @Test fun resumesTheExplicitTaskAndClosesItsResultStream() {
        val intent = Intent(Intent.ACTION_MAIN)
            .addCategory(Intent.CATEGORY_LAUNCHER)
            .setClassName("dev.vilox.demo", "dev.vilox.demo.MainActivity\$Alias")
            .setFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_REORDER_TO_FRONT or Intent.FLAG_ACTIVITY_SINGLE_TOP)
        activateApp(ShadowInstrumentation.getInstrumentation().uiAutomation, intent, 10)
        assertEquals(
            "am start -W --user 10 " +
                "-n dev.vilox.demo/dev.vilox.demo.MainActivity\$Alias -f ${intent.flags} " +
                "-a android.intent.action.MAIN -c android.intent.category.LAUNCHER",
            Automation.command
        )
        assertFalse(Automation.reader!!.fileDescriptor.valid())
    }

    @Test fun missingResultCannotClaimSuccessfulActivation() {
        Automation.output = "Starting: Intent { cmp=dev.vilox.demo/.MainActivity }\n"
        assertThrows(IllegalStateException::class.java) {
            activateApp(ShadowInstrumentation.getInstrumentation().uiAutomation,
                Intent().setClassName("dev.vilox.demo", "dev.vilox.demo.MainActivity"), 10)
        }
        assertFalse(Automation.reader!!.fileDescriptor.valid())
    }

    @Test fun missingComponentCannotDispatchAnUnscopedLaunch() {
        assertThrows(IllegalArgumentException::class.java) {
            activateApp(ShadowInstrumentation.getInstrumentation().uiAutomation, Intent(Intent.ACTION_MAIN), 10)
        }
        assertEquals("", Automation.command)
    }

    @Implements(UiAutomation::class)
    class Automation : ShadowUiAutomation() {
        companion object {
            var output = ""
            var command = ""
            var reader: ParcelFileDescriptor? = null
        }
        @Implementation
        protected fun executeShellCommand(value: String): ParcelFileDescriptor {
            command = value
            val pipe = ParcelFileDescriptor.createPipe()
            reader = pipe[0]
            ParcelFileDescriptor.AutoCloseOutputStream(pipe[1]).use { it.write(output.toByteArray()) }
            return pipe[0]
        }
    }
}
