package dev.vilox.mobile

import org.junit.Assert.assertEquals
import org.junit.Assert.assertThrows
import org.junit.Test

class ExecutionSessionTest {
    @Test
    fun completedTaskStoppedAtFinishFailsWithPartialEffect() {
        val session = ExecutionSession("device-1", now = { 100L })
        val admitted = session.begin("request-1", session.id, 1_000L) as ExecutionSession.Admission.Accepted
        assertEquals("stopping", session.stop().state)

        val reply = session.finish(admitted.task, "completed", "SDK_COMPLETED")

        assertEquals("failed", reply.status)
        assertEquals("EXECUTION_SESSION_STOPPING", reply.code)
        assertEquals(true, reply.partial)
    }

    @Test
    fun completedTaskPastDeadlineFailsWithTimeoutAndPartialEffect() {
        var clock = 100L
        val session = ExecutionSession("device-1", now = { clock })
        val admitted = session.begin("request-1", session.id, 150L) as ExecutionSession.Admission.Accepted
        clock = 150L

        val reply = session.finish(admitted.task, "completed", "SDK_COMPLETED")

        assertEquals("failed", reply.status)
        assertEquals("EXECUTION_TIMEOUT", reply.code)
        assertEquals(true, reply.partial)
    }

    @Test
    fun closeDuringActiveReadStopsAdmissionAndCleansUpOnceOnRelease() {
        val session = ExecutionSession("device-1", now = { 0L })
        val read = session.beginRead()
        var cleanups = 0

        val stopped = session.close {
            cleanups++
            assertEquals("stopping", session.status().state)
            assertEquals("stopping", session.stop().state)
            assertEquals("stopping", session.close { cleanups += 100 }.state)
        }

        assertEquals("stopping", stopped.state)
        assertEquals(0, cleanups)
        assertEquals("stopping", session.close { cleanups += 1_000 }.state)
        assertEquals(0, cleanups)
        val rejected = session.begin("request-1", session.id) as ExecutionSession.Admission.Rejected
        assertEquals("EXECUTION_SESSION_STOPPING", rejected.reply.code)
        assertThrows(ExecutionSession.Stopped::class.java) { session.beginRead() }
        assertThrows(ExecutionSession.Stopped::class.java) { session.beginQualification() }
        assertThrows(ExecutionSession.Stopped::class.java) { session.checkCurrent(read) }
        assertEquals("stopping", session.status().state)

        session.release(read)

        assertEquals(1, cleanups)
        assertEquals("stopped", session.status().state)
        session.close { cleanups += 10 }
        assertEquals(1, cleanups)
    }

    @Test
    fun closeDuringActiveExecuteTaskCleansUpOnceAfterFinish() {
        val session = ExecutionSession("device-1", now = { 100L })
        val admitted = session.begin("request-1", session.id, 1_000L) as ExecutionSession.Admission.Accepted
        var cleanups = 0

        session.close {
            cleanups++
            assertEquals("stopping", session.status().state)
            assertEquals("stopping", session.stop().state)
        }
        assertEquals(0, cleanups)

        val reply = session.finish(admitted.task, "completed", "SDK_COMPLETED")

        assertEquals("failed", reply.status)
        assertEquals("EXECUTION_SESSION_STOPPING", reply.code)
        assertEquals(true, reply.partial)
        assertEquals(1, cleanups)
        assertEquals("stopped", session.status().state)
    }

    @Test
    fun closeWhenIdleRunsCleanupOnce() {
        val session = ExecutionSession("device-1", now = { 0L })
        var cleanups = 0

        assertEquals("stopped", session.close {
            cleanups++
            assertEquals("stopping", session.status().state)
        }.state)
        assertEquals(1, cleanups)
        assertEquals("stopped", session.status().state)
        session.close { cleanups++ }
        assertEquals(1, cleanups)
    }

    @Test
    fun stoppedSessionStillAllowsQualificationUntilClosed() {
        val session = ExecutionSession("device-1", now = { 0L })
        assertEquals("stopped", session.stop().state)
        val qualification = session.beginQualification()
        session.release(qualification)
        var cleanups = 0
        session.close { cleanups++ }
        assertEquals(1, cleanups)
        assertThrows(ExecutionSession.Stopped::class.java) { session.beginQualification() }
    }
}
