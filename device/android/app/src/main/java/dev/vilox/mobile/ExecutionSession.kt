package dev.vilox.mobile

import java.util.UUID
import dev.vilox.mobile.protocol.NativeExecutionReply
import dev.vilox.mobile.protocol.NativeExecutionStatus
import dev.vilox.mobile.protocol.NativeSessionStopResult
import dev.vilox.mobile.protocol.NativeActResult
import dev.vilox.mobile.protocol.NativeActQueryResult

/** One live UI task. Act outcomes live exactly as long as this in-memory session. */
internal class ExecutionSession(val deviceId: String) {
    val id: String = UUID.randomUUID().toString().replace("-", "")
    class Task internal constructor(val requestId: String, val sequence: String?, val deadlineMs: Long? = null) {
        fun expired(): Boolean = deadlineMs?.let { System.nanoTime() / 1_000_000 >= it } == true
    }
    sealed class Admission {
        data class Accepted(val task: Task) : Admission()
        data class Rejected(val reply: NativeExecutionReply) : Admission()
    }
    class Stopped : IllegalStateException("EXECUTION_SESSION_STOPPING")
    private val lock = Any()
    private var active: Task? = null
    private var stopping = false
    private var restartRequired = false
    private var highestSequence = "0"
    private data class ActionRecord(val request: String, var result: NativeActResult? = null)
    private val actions = linkedMapOf<String, ActionRecord>()

    sealed class ActionAdmission {
        data class Accepted(val task: Task) : ActionAdmission()
        data class Existing(val result: NativeActResult?) : ActionAdmission()
        data class Rejected(val code: String) : ActionAdmission()
    }

    fun beginAction(actionId: String, sessionId: String, sequence: String, request: String): ActionAdmission = synchronized(lock) {
        if (sessionId != id) return@synchronized ActionAdmission.Rejected("SESSION_CHANGED")
        actions[actionId]?.let { record ->
            return@synchronized if (record.request == request) ActionAdmission.Existing(record.result)
                else ActionAdmission.Rejected("INVALID_REQUEST")
        }
        when (val admission = begin(actionId, sessionId, sequence)) {
            is Admission.Accepted -> {
                actions[actionId] = ActionRecord(request)
                ActionAdmission.Accepted(admission.task)
            }
            is Admission.Rejected -> ActionAdmission.Rejected(when (admission.reply.code) {
                "NATIVE_SESSION_CHANGED" -> "SESSION_CHANGED"
                "EXECUTION_SESSION_STOPPING" -> "SESSION_STOPPING"
                "EXECUTION_SESSION_BUSY" -> "SESSION_BUSY"
                "EXECUTION_SEQUENCE_INVALID" -> "SEQUENCE_INVALID"
                else -> "SEQUENCE_CONSUMED"
            })
        }
    }

    fun finishAction(task: Task, result: NativeActResult) = synchronized(lock) {
        check(result.sessionId == id && result.actionId == task.requestId)
        check(active === task)
        checkNotNull(actions[task.requestId]).result = result
        active = null
        if (result.effect == "unknown") { stopping = true; restartRequired = true }
        (lock as java.lang.Object).notifyAll()
    }

    fun queryAction(sessionId: String, actionId: String, waitMs: Long, current: () -> Unit = {}): NativeActQueryResult {
        val started = System.nanoTime()
        synchronized(lock) {
            while (true) {
                current()
                val record = if (sessionId == id) actions[actionId] else null
                if (record == null) return NativeActQueryResult(actionId, "unknown")
                record.result?.let { return NativeActQueryResult(actionId, "finished", it) }
                val remaining = waitMs - (System.nanoTime() - started) / 1_000_000
                if (remaining <= 0) return NativeActQueryResult(actionId, "running")
                (lock as java.lang.Object).wait(minOf(remaining, 100))
            }
        }
    }

    fun begin(requestId: String, sessionId: String, sequence: String, deadlineMs: Long? = null): Admission = synchronized(lock) {
        fun reject(code: String) = Admission.Rejected(NativeExecutionReply(requestId, sessionId, "rejected", code))
        if (sessionId != id) return@synchronized reject("NATIVE_SESSION_CHANGED")
        if (!Regex("[1-9][0-9]{0,18}").matches(sequence))
            return@synchronized reject("EXECUTION_SEQUENCE_INVALID")
        if (sequence.length < highestSequence.length || sequence.length == highestSequence.length && sequence <= highestSequence)
            return@synchronized reject("EXECUTION_SEQUENCE_CONSUMED")
        // Remember only a scalar high-water mark. A rejected busy command must
        // not become executable later through a transport's implicit resend.
        highestSequence = sequence
        if (stopping) return@synchronized reject("EXECUTION_SESSION_STOPPING")
        if (active != null) return@synchronized reject("EXECUTION_SESSION_BUSY")
        Admission.Accepted(Task(requestId, sequence, deadlineMs).also { active = it })
    }

    fun beginRead(): Task = synchronized(lock) {
        if (stopping) throw Stopped()
        check(active == null) { "EXECUTION_SESSION_BUSY" }
        Task(UUID.randomUUID().toString(), null).also { active = it }
    }

    // A stopped session can qualify its original SDK before replacement, but
    // an unconfirmed executor must be prepared again rather than reopened.
    fun beginQualification(): Task = synchronized(lock) {
        if (restartRequired) throw Stopped()
        check(active == null) { "EXECUTION_SESSION_BUSY" }
        Task(UUID.randomUUID().toString(), null).also { active = it }
    }

    fun checkCurrent(task: Task) = synchronized(lock) {
        if (stopping || active !== task || task.expired()) throw Stopped()
    }

    fun remainingMillis(task: Task): Long = synchronized(lock) {
        checkCurrent(task)
        (checkNotNull(task.deadlineMs) - System.nanoTime() / 1_000_000).coerceAtLeast(0)
    }

    fun <T> step(task: Task, action: () -> T): T {
        checkCurrent(task)
        // Control/status never wait for the SDK lock. Stop remains 'stopping'
        // until the actual current call and its input cleanup have returned.
        return action()
    }

    fun finish(task: Task, status: String, code: String, partial: Boolean = false): NativeExecutionReply = synchronized(lock) {
        require(status in listOf("completed", "failed", "rejected", "interrupted"))
        check(active === task) { "EXECUTION_TASK_CHANGED" }
        // A synchronous SDK call and owned input cleanup must actually return
        // before this slot is released. Their late success remains a partial
        // effect, while an unconfirmed SDK outcome stays interrupted.
        val expired = task.expired()
        val terminalStatus = if (expired && status == "completed") "failed" else status
        val terminalCode = if (expired && status != "interrupted") "EXECUTION_TIMEOUT" else code
        active = null
        if (terminalStatus == "interrupted") {
            stopping = true
            restartRequired = true
        }
        reply(task.requestId, terminalStatus, terminalCode).copy(partial = partial || expired && status == "completed")
    }

    fun finishRead(task: Task) = synchronized(lock) {
        check(active === task) { "EXECUTION_TASK_CHANGED" }
        active = null
    }

    fun requireRestart() = synchronized(lock) { stopping = true; restartRequired = true }

    fun stop(): NativeSessionStopResult = synchronized(lock) {
        stopping = true
        NativeSessionStopResult(id, when {
            active != null -> "stopping"
            restartRequired -> "restart_required"
            else -> "stopped"
        })
    }

    fun status(): NativeExecutionStatus = synchronized(lock) {
        NativeExecutionStatus(id, when {
            stopping && active == null && restartRequired -> "restart_required"
            stopping && active == null -> "stopped"
            stopping -> "stopping"
            active != null -> "running"
            else -> "idle"
        }, active?.requestId)
    }

    private fun reply(requestId: String, status: String, code: String) = NativeExecutionReply(requestId, id, status, code)
}
