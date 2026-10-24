package dev.vilox.mobile

import java.util.UUID
import dev.vilox.mobile.protocol.NativeExecutionReply
import dev.vilox.mobile.protocol.NativeExecutionStatus
import dev.vilox.mobile.protocol.NativeSessionStopResult

/** One live UI task. No files, result history, acknowledgement or recovery ledger. */
internal class ExecutionSession(val deviceId: String) {
    val id: String = UUID.randomUUID().toString().replace("-", "")
    class Task internal constructor(val requestId: String, val sequence: String?)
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

    fun begin(requestId: String, sessionId: String, sequence: String): Admission = synchronized(lock) {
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
        Admission.Accepted(Task(requestId, sequence).also { active = it })
    }

    fun beginRead(): Task = synchronized(lock) {
        if (stopping) throw Stopped()
        check(active == null) { "EXECUTION_SESSION_BUSY" }
        Task(UUID.randomUUID().toString(), null).also { active = it }
    }

    fun checkCurrent(task: Task) = synchronized(lock) {
        if (stopping || active !== task) throw Stopped()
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
        active = null
        if (status == "interrupted") {
            stopping = true
            restartRequired = true
        }
        reply(task.requestId, status, code).copy(partial = partial)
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
