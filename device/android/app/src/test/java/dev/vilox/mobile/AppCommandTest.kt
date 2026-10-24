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
@Config(sdk = [24, 35], shadows = [AppCommandTest.Automation::class])
class AppCommandTest {
    @Before fun resetOutput() {
        Automation.output = "Status: ok\n\n__VILOX_APP_RESULT__1:launch:0\n"
        Automation.command = ""
        Automation.reader = null
    }

    @Test fun explicitTaskArgumentsRemainLiteralAndTheOriginalResultStreamIsClosed() {
        val intent=Intent(Intent.ACTION_MAIN).addCategory(Intent.CATEGORY_LAUNCHER)
            .setClassName("dev.vilox.demo","dev.vilox.demo.MainActivity$"+"Alias")
            .setFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_REORDER_TO_FRONT or Intent.FLAG_ACTIVITY_SINGLE_TOP)
        val command=AppCommand(ShadowInstrumentation.getInstrumentation().uiAutomation,"/data/local/tmp/vilox-app-command-prepare_test.sh",10)
        val extras=mapOf("message" to "literal 'value' \n雪\n", "empty" to "")
        val args=command.launchArguments(intent,extras)
        val result=command.finish(command.start("1","launch",args),"1","launch")
        assertTrue(result.launched)
        val tokens=Automation.command.split(' ')
        assertEquals(listOf("/system/bin/sh","/data/local/tmp/vilox-app-command-prepare_test.sh","1","launch"),tokens.take(4))
        assertEquals(args,tokens.drop(4).map { String(android.util.Base64.decode(it.removePrefix("x"),android.util.Base64.DEFAULT),Charsets.UTF_8) })
        assertFalse(Automation.reader!!.fileDescriptor.valid())
    }

    @Test fun missingOrForeignCompletionCannotClaimSuccessfulActivation() {
        val command=AppCommand(ShadowInstrumentation.getInstrumentation().uiAutomation,"/data/local/tmp/vilox-app-command-prepare_test.sh",10)
        val args=command.terminationArguments("dev.vilox.demo")
        for(output in listOf("Status: ok\n","\n__VILOX_APP_RESULT__2:terminate:0\n","\n__VILOX_APP_RESULT__1:launch:0\n")) {
            Automation.output=output
            assertThrows(IllegalStateException::class.java) { command.finish(command.start("1","terminate",args),"1","terminate") }
            assertFalse(Automation.reader!!.fileDescriptor.valid())
        }
    }

    @Test fun completedToolFailureIsDistinctFromAnUnconfirmedResult() {
        val command=AppCommand(ShadowInstrumentation.getInstrumentation().uiAutomation,"/data/local/tmp/vilox-app-command-prepare_test.sh",10)
        Automation.output="tool error\n\n__VILOX_APP_RESULT__1:terminate:7\n"
        val result=command.finish(command.start("1","terminate",command.terminationArguments("dev.vilox.demo")),"1","terminate")
        assertEquals(7,result.exitCode)
        assertFalse(result.launched)
    }

    @Test fun invalidComponentOrAppCannotDispatchAnUnscopedCommand() {
        val command=AppCommand(ShadowInstrumentation.getInstrumentation().uiAutomation,"/data/local/tmp/vilox-app-command-prepare_test.sh",10)
        assertThrows(IllegalArgumentException::class.java) { command.launchArguments(Intent(Intent.ACTION_MAIN)) }
        assertThrows(IllegalArgumentException::class.java) { command.terminationArguments("app; touch injected") }
        assertEquals("",Automation.command)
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
