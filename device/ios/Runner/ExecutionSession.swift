import Foundation

/// One in-memory owner for all work entering XCTest. Transport lifetime is
/// independent: a lost response never makes an SDK call stop or run twice.
final class ExecutionSession {
    final class Task {
        let requestId: String?
        fileprivate init(requestId: String? = nil) { self.requestId = requestId }
    }

    enum Admission {
        case accepted(Task)
        case rejected(NativeExecutionReply)
    }

    enum Failure: Error { case changed, stopping, busy }

    let id: String
    private let lock = NSLock()
    private var state = "idle"
    private var active: Task?
    private var stopHandler: (() -> Void)?
    private var highWater: UInt64 = 0

    init(id: String = UUID().uuidString.replacingOccurrences(of: "-", with: "")) { self.id = id }

    func begin(requestId: String, sessionId: String, sequence: String) -> Admission {
        lock.lock()
        defer { lock.unlock() }
        func reject(_ code: String) -> Admission {
            .rejected(NativeExecutionReply(requestId: requestId, sessionId: sessionId,
                status: "rejected", code: code, partial: nil))
        }
        guard sessionId == id else { return reject("NATIVE_SESSION_CHANGED") }
        guard state == "idle" || state == "running" else { return reject("NATIVE_SESSION_STOPPING") }
        guard sequence.first != "0", !sequence.isEmpty, sequence.utf8.count <= 19,
              sequence.utf8.allSatisfy({ (48...57).contains($0) }),
              let next = UInt64(sequence), next > highWater else { return reject("NATIVE_SEQUENCE_REJECTED") }
        // Even a busy request is consumed. It must not become an executable
        // command after the caller has already received a rejection.
        highWater = next
        guard active == nil else { return reject("NATIVE_EXECUTOR_BUSY") }
        let task = Task(requestId: requestId)
        active = task
        state = "running"
        return .accepted(task)
    }

    func beginRead(sessionId: String) throws -> Task {
        lock.lock()
        defer { lock.unlock() }
        guard sessionId == id else { throw Failure.changed }
        guard state == "idle" || state == "running" else { throw Failure.stopping }
        guard active == nil else { throw Failure.busy }
        let task = Task()
        active = task
        state = "running"
        return task
    }

    /// Called immediately before each SDK mutation, never while holding the
    /// lock across SDK work. A stop after this admission waits for its callback.
    func checkActive(_ task: Task) throws {
        lock.lock()
        defer { lock.unlock() }
        guard active === task else { throw Failure.changed }
        guard state == "running" else { throw Failure.stopping }
    }

    func checkReadable() throws {
        lock.lock()
        defer { lock.unlock() }
        guard state == "running" else { throw Failure.stopping }
    }

    func finish(_ task: Task, status: String, code: String? = nil, partial: Bool = false) -> NativeExecutionReply? {
        lock.lock()
        defer { lock.unlock() }
        guard active === task, let requestId = task.requestId else { return nil }
        active = nil
        stopHandler = nil
        state = status == "interrupted" ? "restart_required" : state == "stopping" ? "stopped" : "idle"
        return NativeExecutionReply(requestId: requestId, sessionId: id, status: status,
            code: code, partial: partial ? true : nil)
    }

    /// A read remains in the same slot until the synchronous SDK call and its
    /// resource cleanup return, even when its HTTP connection has disappeared.
    func finishRead(_ task: Task) {
        lock.lock()
        defer { lock.unlock() }
        guard active === task, task.requestId == nil else { return }
        active = nil
        state = state == "stopping" ? "stopped" : "idle"
    }

    func stop() -> NativeSessionStopResult {
        lock.lock()
        if state != "restart_required" { state = active == nil ? "stopped" : "stopping" }
        let result = NativeSessionStopResult(sessionId: id, state: state)
        let handler = stopHandler
        stopHandler = nil
        lock.unlock()
        handler?()
        return result
    }

    /// Optional cooperative cancellation for work waiting between SDK calls.
    /// An in-flight SDK call never registers a synthetic completion handler.
    func onStop(_ task: Task, _ handler: (() -> Void)?) {
        lock.lock()
        guard active === task else { lock.unlock(); return }
        let stopped = state == "stopping"
        stopHandler = stopped ? nil : handler
        lock.unlock()
        if stopped { handler?() }
    }

    func status() -> NativeExecutionStatus {
        lock.lock()
        defer { lock.unlock() }
        return NativeExecutionStatus(sessionId: id, state: state, activeRequestId: active?.requestId)
    }
}
