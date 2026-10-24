package dev.vilox.mobile

import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean
import org.junit.Assert.*
import org.junit.Test

class ExecutionSessionTest {
    private fun begin(session: ExecutionSession, sequence: Long) = session.begin("request-$sequence", session.id, sequence.toString())
    private fun accept(session: ExecutionSession, sequence: Long) =
        (begin(session, sequence) as ExecutionSession.Admission.Accepted).task

    @Test fun stopAcknowledgementDoesNotPretendTheSdkHasFinished() {
        val session = ExecutionSession("device")
        val task = accept(session, 1)
        val entered = CountDownLatch(1)
        val release = CountDownLatch(1)
        val finished = CountDownLatch(1)
        val secondEffect = AtomicBoolean()
        val native = Thread {
            try {
                session.step(task) { entered.countDown(); assertTrue(release.await(5, TimeUnit.SECONDS)) }
                try { session.step(task) { secondEffect.set(true) }; fail("stopped task dispatched another step") }
                catch (_: ExecutionSession.Stopped) { }
                session.finish(task, "failed", "TASK_STOPPED_AFTER_COMPLETED_STEP", partial = true)
            } finally { finished.countDown() }
        }
        native.start()
        try {
            assertTrue(entered.await(5, TimeUnit.SECONDS))
            assertEquals("stopping", session.stop().state)
            assertEquals("request-1", session.status().activeRequestId)
            assertEquals(1, finished.count)
        } finally {
            release.countDown()
            assertTrue(finished.await(5, TimeUnit.SECONDS))
            native.join()
        }
        assertFalse(secondEffect.get())
        assertEquals("stopped", session.status().state)
    }

    @Test fun busyAndDuplicateRequestsNeverBecomeQueuedEffects() {
        val session = ExecutionSession("device")
        val first = accept(session, 1)
        val busy = begin(session, 2) as ExecutionSession.Admission.Rejected
        assertEquals("EXECUTION_SESSION_BUSY", busy.reply.code)
        session.finish(first, "completed", "SDK_RETURNED")
        val duplicate = begin(session, 2) as ExecutionSession.Admission.Rejected
        assertEquals("EXECUTION_SEQUENCE_CONSUMED", duplicate.reply.code)
        val next = accept(session, 3)
        assertEquals("request-3", session.status().activeRequestId)
        session.finish(next, "completed", "SDK_RETURNED")
        assertEquals("idle", session.status().state)
        assertNull(session.status().activeRequestId)
    }

    @Test fun uncertainSdkCompletionRequiresAnExecutorRestartNotAStoredResult() {
        val session = ExecutionSession("device")
        session.finish(accept(session, 1), "interrupted", "SDK_COMPLETION_UNAVAILABLE")
        assertEquals("restart_required", session.stop().state)
        assertEquals("restart_required", session.status().state)
        assertTrue(begin(session, 2) is ExecutionSession.Admission.Rejected)
        val replacement = ExecutionSession("device")
        assertNotEquals(session.id, replacement.id)
        assertTrue(begin(replacement, 1) is ExecutionSession.Admission.Accepted)
    }

    @Test fun readCleanupRetainsItsSlotUntilItActuallyReturns() {
        val session = ExecutionSession("device")
        val read = session.beginRead()
        assertEquals("stopping", session.stop().state)
        assertThrows(ExecutionSession.Stopped::class.java) { session.checkCurrent(read) }
        assertEquals("stopping", session.status().state)
        session.finishRead(read)
        assertEquals("stopped", session.status().state)
    }
}
