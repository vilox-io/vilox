import Foundation

enum XCTestIssueKind: String {
    case command, lifecycle, read, act, mjpegFrame = "mjpeg_frame"
}

struct XCTestIssueSettlement: Equatable {
    let issueCount: Int
    let dispatched: Bool
    var hasIssues: Bool { issueCount > 0 }
}

/// The issue record belongs to one command, read, Act or MJPEG frame. It is
/// never a process-wide flag, so another queue cannot consume or clear it.
final class XCTestIssueOwner {
    let kind: XCTestIssueKind
    let trace: String
    fileprivate var dispatched = false
    fileprivate var issueCount = 0
    fileprivate var settled = false
    fileprivate var settlement: XCTestIssueSettlement?

    fileprivate init(kind: XCTestIssueKind, trace: String) {
        self.kind = kind
        self.trace = trace
    }
}

private final class XCTestIssueOwnerStack: NSObject {
    var owners: [XCTestIssueOwner] = []
}

/// Only the active call scope on the current thread attributes an XCTest
/// issue. Late or operation-outside issues are logged without touching any
/// other operation's owner.
final class XCTestIssueRegistry {
    static let shared = XCTestIssueRegistry()

    private let lock = NSLock()
    private let stackKey: String
    private var nextSequence: UInt64 = 0

    init() {
        stackKey = "ViloxXCTestIssueOwners.\(UUID().uuidString)"
    }

    func beginOwner(kind: XCTestIssueKind, trace: String) -> XCTestIssueOwner {
        XCTestIssueOwner(kind: kind, trace: trace)
    }

    func withOwner<T>(_ owner: XCTestIssueOwner, _ body: () throws -> T) rethrows -> T {
        let dictionary = Thread.current.threadDictionary
        let stack: XCTestIssueOwnerStack
        if let existing = dictionary[stackKey] as? XCTestIssueOwnerStack {
            stack = existing
        } else {
            stack = XCTestIssueOwnerStack()
            dictionary[stackKey] = stack
        }
        // Re-entering the same owner does not nest or disturb its trace.
        if stack.owners.last === owner { return try body() }
        let previousTrace = dictionary["ViloxExecutionTrace"]
        stack.owners.append(owner)
        dictionary["ViloxExecutionTrace"] = owner.trace
        defer {
            stack.owners.removeLast()
            if stack.owners.isEmpty { dictionary.removeObject(forKey: stackKey) }
            if let previousTrace { dictionary["ViloxExecutionTrace"] = previousTrace }
            else { dictionary.removeObject(forKey: "ViloxExecutionTrace") }
        }
        return try body()
    }

    private var currentOwner: XCTestIssueOwner? {
        (Thread.current.threadDictionary[stackKey] as? XCTestIssueOwnerStack)?.owners.last
    }

    private static func label(for type: Int) -> String {
        switch type {
        case 0: return "assertion_failure"
        case 1: return "thrown_error"
        case 2: return "uncaught_exception"
        case 3: return "performance_regression"
        case 4: return "system"
        case 5: return "unmatched_expected_failure"
        default: return "unknown"
        }
    }

    /// Only a fixed XCTIssue type label crosses this boundary. XCTest text,
    /// source locations, attachments and associated errors are not read.
    func recordCurrentThreadIssue(type: Int) {
        let owner = currentOwner
        let typeLabel = Self.label(for: type)
        var ownerKind: String?
        var reason: String?
        var trace = ""
        lock.lock()
        nextSequence &+= 1
        let sequence = nextSequence
        if let owner {
            trace = owner.trace
            if owner.settled {
                ownerKind = owner.kind.rawValue
                reason = "owner_settled"
            } else {
                owner.issueCount += 1
                ownerKind = owner.kind.rawValue
            }
        } else {
            trace = Thread.current.threadDictionary["ViloxExecutionTrace"] as? String ?? ""
            reason = "no_owner"
        }
        lock.unlock()
        if let reason {
            NSLog("Vilox native diagnostic: event=xctest_issue_unattributed reason=%@ owner=%@ requestId=%@ type=%@ sequence=%llu",
                  reason, ownerKind ?? "none", trace, typeLabel, sequence)
        } else {
            NSLog("Vilox native diagnostic: event=xctest_issue_intercepted owner=%@ requestId=%@ type=%@ sequence=%llu",
                  ownerKind ?? "none", trace, typeLabel, sequence)
        }
    }

    func markDispatched(_ owner: XCTestIssueOwner) -> Bool {
        lock.lock()
        defer { lock.unlock() }
        guard !owner.settled, owner.issueCount == 0 else { return false }
        owner.dispatched = true
        return true
    }

    func hasIssues(_ owner: XCTestIssueOwner) -> Bool {
        lock.lock()
        defer { lock.unlock() }
        return owner.issueCount > 0
    }

    func wasDispatched(_ owner: XCTestIssueOwner) -> Bool {
        lock.lock()
        defer { lock.unlock() }
        return owner.dispatched
    }

    func settle(_ owner: XCTestIssueOwner) -> XCTestIssueSettlement {
        lock.lock()
        if let settlement = owner.settlement {
            lock.unlock()
            return settlement
        }
        let settlement = XCTestIssueSettlement(issueCount: owner.issueCount, dispatched: owner.dispatched)
        owner.settled = true
        owner.settlement = settlement
        let kind = owner.kind.rawValue, trace = owner.trace
        lock.unlock()
        if settlement.hasIssues {
            NSLog("Vilox native diagnostic: event=xctest_issue_settled owner=%@ requestId=%@ dispatched=%d count=%d",
                  kind, trace, settlement.dispatched ? 1 : 0, settlement.issueCount)
        }
        return settlement
    }

    func currentHasOwner() -> Bool {
        guard let owner = currentOwner else { return false }
        lock.lock()
        defer { lock.unlock() }
        return !owner.settled
    }

    func currentHasIssues() -> Bool {
        guard let owner = currentOwner else { return false }
        return hasIssues(owner)
    }

    func currentWasDispatched() -> Bool {
        guard let owner = currentOwner else { return false }
        return wasDispatched(owner)
    }

    func markCurrentDispatched() -> Bool {
        guard let owner = currentOwner else { return false }
        return markDispatched(owner)
    }
}

@objc(ViloxIssueBridge)
final class ViloxIssueBridge: NSObject {
    @objc static func currentHasOwner() -> Bool {
        XCTestIssueRegistry.shared.currentHasOwner()
    }

    @objc static func currentHasIssues() -> Bool {
        XCTestIssueRegistry.shared.currentHasIssues()
    }

    @objc static func currentWasDispatched() -> Bool {
        XCTestIssueRegistry.shared.currentWasDispatched()
    }

    @objc static func markCurrentDispatched() -> Bool {
        XCTestIssueRegistry.shared.markCurrentDispatched()
    }
}

/// One in-memory owner for all work entering XCTest. Transport lifetime is
/// independent: a lost response never makes an SDK call stop or run twice.
final class ExecutionSession {
    final class Task {
        let requestId: String?
        let deadline: UInt64?
        let issueOwner: XCTestIssueOwner
        fileprivate var actionId: String?
        fileprivate var completedEffect = false
        fileprivate init(requestId: String? = nil, deadline: UInt64? = nil,
                         registry: XCTestIssueRegistry, kind: XCTestIssueKind, trace: String) {
            self.requestId = requestId; self.deadline = deadline
            self.issueOwner = registry.beginOwner(kind: kind, trace: trace)
        }
    }

    enum Admission {
        case accepted(Task)
        case rejected(NativeExecutionReply)
    }

    enum Failure: Error { case changed, stopping, busy }
    struct DeadlineExpired: Error {}

    let id: String
    private let issueRegistry: XCTestIssueRegistry
    private let lock = NSLock()
    private var state = "idle"
    private var active: Task?
    private var stopHandler: (() -> Void)?
    private final class Action {
        let fingerprint: Data
        var result: NativeActResult?
        var waiters: [UUID: (NativeActResult) -> Void] = [:]
        init(_ fingerprint: Data) { self.fingerprint = fingerprint }
    }
    // Session lifetime is the deduplication boundary. Count-based eviction
    // could make an acknowledged ID executable again after a reconnect.
    private var actions: [String: Action] = [:]

    init(id: String = UUID().uuidString.replacingOccurrences(of: "-", with: ""),
         issueRegistry: XCTestIssueRegistry = .shared) {
        self.id = id
        self.issueRegistry = issueRegistry
    }

    static func deadline(started: UInt64, timeoutMs: Int64) -> UInt64 {
        let budget = UInt64(clamping: timeoutMs).multipliedReportingOverflow(by: 1_000_000)
        let end = started.addingReportingOverflow(budget.partialValue)
        return budget.overflow || end.overflow ? UInt64.max : end.partialValue
    }

    func begin(requestId: String, sessionId: String, sequence: String, deadline: UInt64,
               trace: String = "", kind: XCTestIssueKind = .command) -> Admission {
        lock.lock()
        defer { lock.unlock() }
        return admit(requestId: requestId, sessionId: sessionId, sequence: sequence,
                     deadline: deadline, trace: trace.isEmpty ? requestId : trace, kind: kind)
    }

    private func admit(requestId: String, sessionId: String, sequence: String, deadline: UInt64? = nil,
                       trace: String = "", kind: XCTestIssueKind = .command) -> Admission {
        func reject(_ code: String) -> Admission {
            .rejected(NativeExecutionReply(requestId: requestId, sessionId: sessionId,
                status: "rejected", code: code, partial: nil))
        }
        guard sessionId == id else { return reject("NATIVE_SESSION_CHANGED") }
        guard state == "idle" || state == "running" else { return reject("NATIVE_SESSION_STOPPING") }
        guard active == nil else { return reject("NATIVE_EXECUTOR_BUSY") }
        if let deadline, DispatchTime.now().uptimeNanoseconds >= deadline { return reject("TIMEOUT") }
        let task = Task(requestId: requestId, deadline: deadline, registry: issueRegistry,
                        kind: kind, trace: trace.isEmpty ? requestId : trace)
        active = task
        state = "running"
        return .accepted(task)
    }

    func beginAct(_ request: NativeActRequest, fingerprint: Data,
                  trace: String = "",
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
        switch admit(requestId: request.actionId, sessionId: request.sessionId, sequence: request.sequence,
                     trace: trace.isEmpty ? request.actionId : trace, kind: .act) {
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
            default: code = "SESSION_BUSY"
            }
            let result = rejected(code)
            record.result = result
            lock.unlock()
            completion(result)
            return nil
        }
    }

    @discardableResult
    func finishAct(_ task: Task, result: NativeActResult) -> NativeActResult {
        lock.lock()
        guard active === task, let actionId = task.actionId, actionId == result.actionId,
              result.sessionId == id, let record = actions[actionId], record.result == nil else {
            lock.unlock()
            return result
        }
        let settlement = issueRegistry.settle(task.issueOwner)
        var settled = result
        if settlement.hasIssues {
            let hadEffect = settlement.dispatched || settled.effect == "applied" || settled.effect == "unknown"
            settled.effect = hadEffect ? "unknown" : "not_applied"
            settled.failure = hadEffect ? "INJECTION_UNCONFIRMED" : "TARGET_FACT_UNAVAILABLE"
            settled.after = nil
        }
        record.result = settled
        let waiters = Array(record.waiters.values)
        record.waiters.removeAll()
        active = nil
        stopHandler = nil
        state = state == "stopping" ? "stopped" : "idle"
        lock.unlock()
        for waiter in waiters { waiter(settled) }
        return settled
    }


    func beginRead(sessionId: String, trace: String = "") throws -> Task {
        lock.lock()
        defer { lock.unlock() }
        guard sessionId == id else { throw Failure.changed }
        guard state == "idle" || state == "running" else { throw Failure.stopping }
        guard active == nil else { throw Failure.busy }
        let task = Task(registry: issueRegistry, kind: .read, trace: trace.isEmpty ? "read" : trace)
        active = task
        state = "running"
        return task
    }

    func withIssueOwner<T>(_ task: Task, _ body: () throws -> T) rethrows -> T {
        try issueRegistry.withOwner(task.issueOwner, body)
    }

    /// Used by synchronous SDK helpers that do not carry the task directly.
    /// The owner is captured before entering the SDK call, then released
    /// before returning; callers that cross an await must re-enter explicitly.
    func withActiveIssueOwner<T>(_ body: () throws -> T) rethrows -> T {
        lock.lock()
        let owner = active?.issueOwner
        lock.unlock()
        guard let owner else { return try body() }
        return try issueRegistry.withOwner(owner, body)
    }

    func hasIssue(_ task: Task) -> Bool {
        issueRegistry.hasIssues(task.issueOwner)
    }

    func wasDispatched(_ task: Task) -> Bool {
        issueRegistry.wasDispatched(task.issueOwner)
    }

    func markDispatched(_ task: Task) -> Bool {
        issueRegistry.markDispatched(task.issueOwner)
    }

    func activeHasIssue() -> Bool {
        lock.lock()
        defer { lock.unlock() }
        guard let active else { return false }
        return issueRegistry.hasIssues(active.issueOwner)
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

    func finish(_ task: Task, status: String, code: String? = nil, partial: Bool = false,
                issueCode: String = "NATIVE_XCTEST_ISSUE") -> NativeExecutionReply? {
        lock.lock()
        defer { lock.unlock() }
        guard active === task, let requestId = task.requestId else { return nil }
        let settlement = issueRegistry.settle(task.issueOwner)
        var settledStatus = status, settledCode = code
        let settledPartial: Bool
        if settlement.hasIssues {
            let hadEffect = settlement.dispatched || task.completedEffect
            settledStatus = hadEffect ? "failed" : "rejected"
            settledCode = issueCode
            settledPartial = hadEffect
        } else {
            if status == "completed" {
                if state == "stopping" {
                    settledStatus = "failed"; settledCode = "NATIVE_SESSION_STOPPING"
                } else if let deadline = task.deadline, DispatchTime.now().uptimeNanoseconds >= deadline {
                    settledStatus = "failed"; settledCode = "TIMEOUT"
                }
            }
            settledPartial = partial || (settledStatus != "completed" && task.completedEffect)
        }
        active = nil
        stopHandler = nil
        state = state == "stopping" ? "stopped" : "idle"
        return NativeExecutionReply(requestId: requestId, sessionId: id, status: settledStatus,
            code: settledCode, partial: settledPartial ? true : nil)
    }

    /// A read remains in the same slot until the synchronous SDK call and its
    /// resource cleanup return, even when its HTTP connection has disappeared.
    @discardableResult
    func finishRead(_ task: Task, response: NativeObservationResponse? = nil) -> NativeObservationResponse? {
        lock.lock()
        guard active === task, task.requestId == nil else {
            lock.unlock()
            return response
        }
        let settlement = issueRegistry.settle(task.issueOwner)
        active = nil
        state = state == "stopping" ? "stopped" : "idle"
        lock.unlock()
        guard let response else { return nil }
        return settlement.hasIssues ? response.withXCTestIssue() : response
    }

    func stop() -> NativeSessionStopResult {
        lock.lock()
        state = active == nil ? "stopped" : "stopping"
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
