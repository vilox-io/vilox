import Foundation
import Dispatch

@main
struct NativeSessionChecks {
    static func task(_ admission: ExecutionSession.Admission) -> ExecutionSession.Task {
        guard case .accepted(let task) = admission else { preconditionFailure("expected admission") }
        return task
    }
    static func rejection(_ admission: ExecutionSession.Admission, _ code: String) {
        guard case .rejected(let reply) = admission else { preconditionFailure("unexpected native admission") }
        precondition(reply.status == "rejected" && reply.code == code)
    }
    static func main() throws {
        let session = ExecutionSession(id: "current-session")
        let active = task(session.begin(requestId: "one", sessionId: session.id, sequence: "1"))
        let entered = DispatchSemaphore(value: 0)
        let release = DispatchSemaphore(value: 0)
        let returned = DispatchSemaphore(value: 0)
        DispatchQueue.global().async {
            try! session.checkActive(active)
            entered.signal()
            release.wait() // The actual SDK boundary has not returned.
            precondition(session.finish(active, status: "completed")?.status == "completed")
            returned.signal()
        }
        entered.wait()
        precondition(session.status().state == "running" && session.status().activeRequestId == "one")
        precondition(session.stop().state == "stopping")
        precondition(session.status().state == "stopping", "stop acknowledgement must not fake SDK completion")
        rejection(session.begin(requestId: "two", sessionId: session.id, sequence: "2"), "NATIVE_SESSION_STOPPING")
        release.signal()
        returned.wait()
        precondition(session.status().state == "stopped")
        precondition(session.finish(active, status: "completed") == nil, "late completion cannot reopen a finished session")

        let serial = ExecutionSession()
        let first = task(serial.begin(requestId: "first", sessionId: serial.id, sequence: "1"))
        rejection(serial.begin(requestId: "busy", sessionId: serial.id, sequence: "2"), "NATIVE_EXECUTOR_BUSY")
        _ = serial.finish(first, status: "completed")
        rejection(serial.begin(requestId: "busy", sessionId: serial.id, sequence: "2"), "NATIVE_SEQUENCE_REJECTED")
        rejection(serial.begin(requestId: "stale", sessionId: "stale", sequence: "3"), "NATIVE_SESSION_CHANGED")
        for sequence in ["0", "01", "-1", "1.0", "1e2", "１２", "99999999999999999999"] {
            rejection(serial.begin(requestId: "invalid", sessionId: serial.id, sequence: sequence), "NATIVE_SEQUENCE_REJECTED")
        }
        let uncertain = task(serial.begin(requestId: "uncertain", sessionId: serial.id, sequence: "3"))
        precondition(serial.finish(uncertain, status: "interrupted")?.status == "interrupted")
        precondition(serial.stop().state == "restart_required")
        precondition(serial.status().activeRequestId == nil)
        rejection(serial.begin(requestId: "unsafe", sessionId: serial.id, sequence: "4"), "NATIVE_SESSION_STOPPING")

        let reading = ExecutionSession()
        let read = try reading.beginRead(sessionId: reading.id)
        rejection(reading.begin(requestId: "racing-input", sessionId: reading.id, sequence: "1"), "NATIVE_EXECUTOR_BUSY")
        precondition(reading.status().activeRequestId == nil)
        precondition(reading.stop().state == "stopping")
        reading.finishRead(read)
        precondition(reading.status().state == "stopped")

        let waiting = ExecutionSession()
        let waitTask = task(waiting.begin(requestId: "background-wait", sessionId: waiting.id, sequence: "1"))
        var calls = 0
        waiting.onStop(waitTask) {
            precondition(waiting.status().state == "stopping", "stop callback must run outside the session lock")
            calls += 1
            _ = waiting.finish(waitTask, status: "failed", code: "NATIVE_SESSION_STOPPING", partial: true)
        }
        _ = waiting.stop()
        _ = waiting.stop()
        precondition(calls == 1 && waiting.status().state == "stopped")
        let wire = try JSONEncoder().encode(NativeExecutionReply(requestId: "wire", sessionId: "scope",
            status: "failed", code: "NATIVE_READBACK_FAILED", partial: true))
        let decoded = try JSONDecoder().decode(NativeExecutionReply.self, from: wire)
        precondition(decoded.partial == true && decoded.status == "failed")
        print("Native session: actual thread/callback lifetime, serialization and serial admission checks passed")
    }
}
