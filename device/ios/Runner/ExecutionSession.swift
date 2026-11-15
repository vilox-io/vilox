import Foundation

/// One in-memory owner for all work entering XCTest. Transport lifetime is
/// independent: a lost response never makes an SDK call stop or run twice.
final class ExecutionSession {
    final class Task {
        let requestId: String?
        let deadline: UInt64?
        fileprivate var actionId: String?
        fileprivate var completedEffect = false
        fileprivate init(requestId: String? = nil, deadline: UInt64? = nil) {
            self.requestId = requestId; self.deadline = deadline
        }
    }

    enum Admission {
        case accepted(Task)
        case rejected(NativeExecutionReply)
    }

    enum Failure: Error { case changed, stopping, busy }
    struct DeadlineExpired: Error {}

    let id: String
    private let lock = NSLock()
    private var state = "idle"
    private var active: Task?
    private var stopHandler: (() -> Void)?
    private var highWater: UInt64 = 0
    private final class Action {
        let fingerprint: Data
        var result: NativeActResult?
        var waiters: [UUID: (NativeActResult) -> Void] = [:]
        init(_ fingerprint: Data) { self.fingerprint = fingerprint }
    }
    // Session lifetime is the deduplication boundary. Count-based eviction
    // could make an acknowledged ID executable again after a reconnect.
    private var actions: [String: Action] = [:]

    init(id: String = UUID().uuidString.replacingOccurrences(of: "-", with: "")) { self.id = id }

    static func deadline(started: UInt64, timeoutMs: Int64) -> UInt64 {
        let budget = UInt64(clamping: timeoutMs).multipliedReportingOverflow(by: 1_000_000)
        let end = started.addingReportingOverflow(budget.partialValue)
        return budget.overflow || end.overflow ? UInt64.max : end.partialValue
    }

    func begin(requestId: String, sessionId: String, sequence: String, deadline: UInt64) -> Admission {
        lock.lock()
        defer { lock.unlock() }
        return admit(requestId: requestId, sessionId: sessionId, sequence: sequence, deadline: deadline)
    }

    private func admit(requestId: String, sessionId: String, sequence: String, deadline: UInt64? = nil) -> Admission {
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
        if let deadline, DispatchTime.now().uptimeNanoseconds >= deadline { return reject("TIMEOUT") }
        let task = Task(requestId: requestId, deadline: deadline)
        active = task
        state = "running"
        return .accepted(task)
    }

    func beginAct(_ request: NativeActRequest, fingerprint: Data,
                  completion: @escaping (NativeActResult) -> Void) -> Task? {
        lock.lock()
        func rejected(_ failure: String) -> NativeActResult {
            NativeActResult(actionId: request.actionId, sessionId: request.sessionId,
                effect: "not_applied", failure: failure, timing: NativeActTiming(resolve: 0, wait: 0, act: 0, verify: 0))
        }
        guard request.sessionId == id else { lock.unlock(); completion(rejected("SESSION_CHANGED")); return nil }
        if let prior = actions[request.actionId] {
            guard prior.fingerprint == fingerprint else { lock.unlock(); completion(rejected("INVALID_REQUEST")); return nil }
            if let result = prior.result { lock.unlock(); completion(result) }
            else { prior.waiters[UUID()] = completion; lock.unlock() }
            return nil
        }
        let record = Action(fingerprint)
        actions[request.actionId] = record
        switch admit(requestId: request.actionId, sessionId: request.sessionId, sequence: request.sequence) {
        case .accepted(let task):
            task.actionId = request.actionId
            record.waiters[UUID()] = completion
            lock.unlock()
            return task
        case .rejected(let reply):
            let code: String
            switch reply.code {
            case "NATIVE_SESSION_CHANGED": code = "SESSION_CHANGED"
            case "NATIVE_SESSION_STOPPING": code = "SESSION_STOPPING"
            case "NATIVE_EXECUTOR_BUSY": code = "SESSION_BUSY"
            default: code = "SEQUENCE_CONSUMED"
            }
            let result = rejected(code)
            record.result = result
            lock.unlock()
            completion(result)
            return nil
        }
    }

    func finishAct(_ task: Task, result: NativeActResult) {
        lock.lock()
        guard active === task, let actionId = task.actionId, actionId == result.actionId,
              result.sessionId == id, let record = actions[actionId], record.result == nil else { lock.unlock(); return }
        record.result = result
        let waiters = Array(record.waiters.values)
        record.waiters.removeAll()
        active = nil
        stopHandler = nil
        state = result.effect == "unknown" ? "restart_required" : state == "stopping" ? "stopped" : "idle"
        lock.unlock()
        for waiter in waiters { waiter(result) }
    }

    func queryAct(sessionId: String, actionId: String, waitMs: Int64,
                  completion: @escaping (NativeActQueryResult) -> Void) throws {
        lock.lock()
        guard sessionId == id else { lock.unlock(); throw Failure.changed }
        guard let record = actions[actionId] else {
            lock.unlock(); completion(NativeActQueryResult(actionId: actionId, status: "unknown")); return
        }
        if let result = record.result {
            lock.unlock(); completion(NativeActQueryResult(actionId: actionId, status: "finished", result: result)); return
        }
        guard waitMs > 0 else {
            lock.unlock(); completion(NativeActQueryResult(actionId: actionId, status: "running")); return
        }
        let waiter = UUID()
        record.waiters[waiter] = { result in
            completion(NativeActQueryResult(actionId: actionId, status: "finished", result: result))
        }
        lock.unlock()
        DispatchQueue.global().asyncAfter(deadline: .now() + .milliseconds(Int(waitMs))) {
            self.lock.lock()
            let pending = record.waiters.removeValue(forKey: waiter) != nil
            self.lock.unlock()
            if pending { completion(NativeActQueryResult(actionId: actionId, status: "running")) }
        }
    }

    // Capture handoffs share the XCTest input slot, while the independent VPN
    // owner survives execution-session stop/replacement. Stop cleanup remains
    // possible after an AX session has stopped; it cannot overlap AX effects.
    func beginCaptureControl(requestId: String) throws -> Task {
        lock.lock()
        defer { lock.unlock() }
        guard state != "restart_required" else { throw Failure.stopping }
        guard active == nil else { throw Failure.busy }
        let task = Task(requestId: requestId)
        active = task
        if state == "idle" { state = "running" }
        return task
    }
    func checkCaptureControl(_ task: Task) throws {
        lock.lock()
        defer { lock.unlock() }
        guard active === task else { throw Failure.changed }
    }
    func finishCaptureControl(_ task: Task) {
        lock.lock()
        defer { lock.unlock() }
        guard active === task else { return }
        active = nil
        if state == "running" { state = "idle" }
        else if state == "stopping" { state = "stopped" }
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
        if let deadline = task.deadline, DispatchTime.now().uptimeNanoseconds >= deadline { throw DeadlineExpired() }
    }

    // Completion is a native fact, independent of a later deadline or stop.
    // Expiry never releases the slot while an SDK call/callback is outstanding.
    func recordCompletedEffect(_ task: Task) {
        lock.lock()
        defer { lock.unlock() }
        task.completedEffect = true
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
        var settledStatus = status, settledCode = code
        if status == "completed" {
            if state == "stopping" {
                settledStatus = "failed"; settledCode = "NATIVE_SESSION_STOPPING"
            } else if let deadline = task.deadline, DispatchTime.now().uptimeNanoseconds >= deadline {
                settledStatus = "failed"; settledCode = "TIMEOUT"
            }
        }
        let settledPartial = partial || (settledStatus != "completed" && task.completedEffect)
        active = nil
        stopHandler = nil
        state = settledStatus == "interrupted" ? "restart_required" : state == "stopping" ? "stopped" : "idle"
        return NativeExecutionReply(requestId: requestId, sessionId: id, status: settledStatus,
            code: settledCode, partial: settledPartial ? true : nil)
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
