import Foundation
import Network
import XCTest
import UIKit

// A physical-device listener is reachable over any interface of the phone —
// including the Wi-Fi LAN it shares with other machines — because usbmuxd and
// the CoreDevice tunnel both terminate inside the device network stack and
// neither carrier's addressing survives a tunnel rebuild. Anything on the LAN
// can therefore open a connection; only a request carrying this preparation's
// token is admitted. The Engine generates the token per preparation and
// injects it through the xctestrun environment, so it never appears in any
// inventory, log or LAN-reachable state. Wire format:
//
//   X-Vilox-Runner-Token: <hex token>
//
// The comparison is constant-time so the response timing carries no
// information about how much of a guessed token was right. A wildcard runner
// started without a token refuses every request: an unconfigured executor
// must not be an open door, not even for the inventory hello leaks.
final class NativeAccess {
  private let expected: [UInt8]?

  init(config: [String: Any]) {
    if let token = config["accessToken"] as? String,
       (32...128).contains(token.utf8.count),
       token.utf8.allSatisfy({ (48...57).contains($0) || (97...102).contains($0) || (65...70).contains($0) }) {
      expected = Array(token.lowercased().utf8)
    } else {
      expected = nil
    }
  }

  var configured: Bool { expected != nil }

  private static func constantTimeEqual(_ a: [UInt8], _ b: [UInt8]) -> Bool {
    guard a.count == b.count else { return false }
    var difference: UInt8 = 0
    for (x, y) in zip(a, b) { difference |= x ^ y }
    return difference == 0
  }

  // Wildcard listeners authenticate; a loopback simulator listener cannot be
  // reached off the Mac kernel and needs none.
  func admits(_ presented: String?) -> Bool {
    guard let expected else { return false }
    guard let presented else { return false }
    return NativeAccess.constantTimeEqual(Array(presented.lowercased().utf8), expected)
  }
}

final class NativeServer {
  private struct Request {
    let path: String
    let params: [String: Any]
    let connectionBoundRead: Bool
    let keepAlive: Bool
    let remaining: Data
    let traceId: String
    let accessToken: String?
  }

  // Only reads follow the response connection's lifetime. Admitted inputs
  // must execute and settle even when their response connection disappears.
  private final class ReadRequest {
    private enum Phase { case queued, reading, responding, closed }
    private let connection: NWConnection
    private let connectionBound: Bool
    private let lock = NSLock()
    private var phase = Phase.queued

    init(_ connection: NWConnection, requestStreamComplete: Bool, connectionBound: Bool) {
      self.connection = connection
      self.connectionBound = connectionBound
      connection.stateUpdateHandler = { [weak self] state in
        switch state {
        case .failed, .cancelled: self?.cancel()
        default: break
        }
      }
      if requestStreamComplete { peerWriteClosed() } else { monitor() }
    }

    private func monitor() {
      connection.receive(minimumIncompleteLength: 1, maximumLength: 1) {
        [self] data, _, complete, error in
        if error != nil || !(data?.isEmpty ?? true) {
          // This connection accepts exactly one framed HTTP request.
          cancel()
        } else if !complete {
          monitor()
        } else {
          peerWriteClosed()
        }
      }
    }

    private func peerWriteClosed() {
      // FIN alone is legal HTTP half-close. Only an explicit connection
      // lifetime declaration makes it abandonment of this read request.
      if connectionBound {
        cancel()
      } else {
        NSLog("Vilox native diagnostic: NATIVE_READ_PEER_WRITE_CLOSED")
      }
    }

    func beginRead() -> Bool {
      lock.lock()
      defer { lock.unlock() }
      guard phase == .queued else { return false }
      phase = .reading
      return true
    }

    func beginResponse() -> Bool {
      lock.lock()
      defer { lock.unlock() }
      guard phase == .reading else { return false }
      phase = .responding
      return true
    }

    // The read keeps its slot until synchronous AX work actually returns.
    // Cancellation only prevents subsequent requests in a multi-target read.
    func checkReading() throws {
      lock.lock()
      defer { lock.unlock() }
      guard phase == .reading else { throw CancellationError() }
    }

    func finish() {
      lock.lock()
      phase = .closed
      lock.unlock()
      connection.cancel()
    }

    private func cancel() {
      lock.lock()
      let previous = phase
      phase = .closed
      lock.unlock()
      guard previous != .closed else { return }
      switch previous {
      case .queued: NSLog("Vilox native diagnostic: NATIVE_READ_CANCELLED_QUEUED")
      case .reading: NSLog("Vilox native diagnostic: NATIVE_READ_CANCELLED_ACTIVE")
      default: break
      }
      connection.cancel()
    }
  }

  private struct Runtime {
    let session: ExecutionSession
    let executor: NativeExecutor
    let capabilities: [String: Any]
  }

  private let deviceId: String
  private let config: [String: Any]
  private let validator: SchemaValidator
  private let listener: NWListener
  private let access: NativeAccess
  private let requiresAccessToken: Bool
  private let controls = DispatchQueue(label: "dev.vilox.mobile.control", attributes: .concurrent)
  private let mjpeg = MJPEGStreamer()
  private let runtimeLock = NSLock()
  private var runtime: Runtime
  private var opening = false
  private let lifetimeLock = NSLock()
  private var stopped = false
  private var stopWaiter: CheckedContinuation<Void, Never>?


  init(config: [String: Any], schema: URL) throws {
    // XCTest owns its main run loop. The async test entry starts us there;
    // synchronously hopping to it can deadlock behind XCTest's own waiter.
    dispatchPrecondition(condition: .onQueue(.main))
    deviceId = try required(config, "deviceId")
    _ = try required(config, "preparationId")
    self.config = config
    let session = ExecutionSession()
    let executor = try NativeExecutor(session: session, config: config)
    let capabilities = executor.capabilities()
    runtime = Runtime(session: session, executor: executor, capabilities: capabilities)
    validator = try SchemaValidator(url: schema)
    let params = NWParameters(tls: nil, tcp: NWProtocolTCP.Options())
    let listenHost = try required(config, "listenHost")
    access = NativeAccess(config: config)
    requiresAccessToken = listenHost == "*"
    guard let rawPort = config["port"] as? Int, rawPort >= 0, rawPort <= 65535,
      let port = NWEndpoint.Port(rawValue: UInt16(rawPort))
    else { throw ViloxError.invalid("port") }
    if listenHost == "*" {
      // Physical devices listen on every interface by design. The executor is
      // reached through usbmuxd while the cable is attached and through the
      // CoreDevice tunnel otherwise; both carriers terminate inside the
      // device network stack, and both die or migrate without warning. A
      // listener pinned to one tunnel address — the previous design — is
      // unreachable the moment usbmuxd rebuilds the tunnel under a new
      // address, which is exactly the failure WebDriverAgent avoids by
      // accepting on any interface. No interface is ever bound ahead of the
      // platform facts: usbmuxd only forwards the exact device port, and the
      // Wi-Fi LAN path is already how the device owner reaches capture.
      listener = try NWListener(using: params, on: port)
    } else {
      // The simulator shares the Mac kernel and binds loopback only; a
      // physical preparation never supplies a host address any more.
      guard IPv4Address(listenHost) != nil || IPv6Address(listenHost) != nil else {
        throw ViloxError.invalid("explicit debug carrier address required")
      }
      params.requiredLocalEndpoint = .hostPort(host: NWEndpoint.Host(listenHost), port: port)
      listener = try NWListener(using: params)
    }
    listener.newConnectionHandler = { [weak self] in self?.accept($0) }
  }

  // Zero requests an OS-assigned port. Report the actual bound port only once
  // Network.framework has completed startup; selecting a free port and later
  // binding it leaves a race with other listeners and outgoing connections.
  func start() throws -> UInt16 {
    let completed = DispatchSemaphore(value: 0)
    let startupLock = NSLock()
    var result: Result<UInt16, Error>?
    listener.stateUpdateHandler = { [listener] state in
      let outcome: Result<UInt16, Error>
      switch state {
      case .ready: outcome = .success(listener.port!.rawValue)
      case .failed(let error): outcome = .failure(error)
      case .cancelled: outcome = .failure(POSIXError(.ECANCELED))
      default: return
      }
      startupLock.lock()
      if result == nil {
        result = outcome
        completed.signal()
      }
      startupLock.unlock()
    }
    listener.start(queue: controls)
    completed.wait()
    listener.stateUpdateHandler = nil
    return try result!.get()
  }
  func stop() {
    mjpeg.stop()
    listener.cancel()
    runtimeLock.lock()
    let current = runtime
    runtimeLock.unlock()
    _ = current.session.stop()
    lifetimeLock.lock()
    stopped = true
    let waiter = stopWaiter
    stopWaiter = nil
    lifetimeLock.unlock()
    waiter?.resume()
  }

  // Keep the single XCTest method alive without polling or occupying its
  // main run loop. Cancellation closes admission and releases this waiter.
  func waitUntilStopped() async {
    await withTaskCancellationHandler(operation: {
      await withCheckedContinuation { continuation in
        lifetimeLock.lock()
        if stopped {
          lifetimeLock.unlock()
          continuation.resume()
        } else {
          stopWaiter = continuation
          lifetimeLock.unlock()
        }
      }
    }, onCancel: { self.stop() })
  }

  private final class Session {
    let connection: NWConnection
    var pending = Data()
    var keepAlive = false
    init(_ connection: NWConnection) { self.connection = connection }
  }

  private func accept(_ connection: NWConnection) {
    connection.start(queue: controls)
    read(Session(connection), buffer: Data())
  }

  private func read(_ session: Session, buffer: Data) {
    do {
      if let request = try parse(buffer, complete: false) {
        session.pending = request.remaining
        session.keepAlive = request.keepAlive
        try route(session, request: request, requestStreamComplete: false)
        return
      }
    } catch {
      session.connection.cancel()
      return
    }
    session.connection.receive(minimumIncompleteLength: 1, maximumLength: 65536) {
      [weak self] data, _, complete, error in
      guard let self = self, error == nil else {
        session.connection.cancel()
        return
      }
      var accumulated = buffer
      if let data = data { accumulated.append(data) }
      do {
        if let request = try self.parse(accumulated, complete: complete) {
          session.pending = request.remaining
          session.keepAlive = request.keepAlive && !complete
          try self.route(session, request: request, requestStreamComplete: complete)
        } else {
          self.read(session, buffer: accumulated)
        }
      } catch { session.connection.cancel() }
    }
  }

  private func parse(_ accumulated: Data, complete: Bool) throws -> Request? {
    guard accumulated.count <= 4 * 1024 * 1024 + 16384 else {
      throw ViloxError.invalid("request budget")
    }
    guard let end = accumulated.range(of: Data("\r\n\r\n".utf8)) else {
      if complete { throw ViloxError.invalid("incomplete request") }
      return nil
    }
    guard end.lowerBound < 16384,
      let head = String(data: accumulated[..<end.lowerBound], encoding: .utf8)
    else {
      throw ViloxError.invalid("request header")
    }
    let lines = head.components(separatedBy: "\r\n")
    let first = lines[0].split(separator: " ")
    guard first.count == 3, first[0] == "POST", first[2] == "HTTP/1.1",
      lines.filter({ $0.lowercased().hasPrefix("content-length:") }).count == 1,
      !lines.contains(where: { $0.lowercased().hasPrefix("transfer-encoding:") }),
      let sizeLine = lines.first(where: { $0.lowercased().hasPrefix("content-length:") }),
      let size = Int(
        sizeLine.split(separator: ":", maxSplits: 1, omittingEmptySubsequences: false)[1]
          .trimmingCharacters(in: .whitespaces)), size >= 2, size <= 4 * 1024 * 1024
    else {
      throw ViloxError.invalid("request framing")
    }
    let body = accumulated[end.upperBound...]
    if body.count < size {
      if complete { throw ViloxError.invalid("incomplete body") }
      return nil
    }
    let path = String(first[1])
    var connectionBoundRead = false
    if path == "/v2/observe" || path == "/v2/candidate" || path == "/v2/app-context" {
      let declarations = lines.dropFirst().filter {
        $0.lowercased().hasPrefix("x-vilox-read-lifetime:")
      }
      guard declarations.count <= 1 else { throw ViloxError.invalid("read lifetime") }
      if let declaration = declarations.first {
        let value = declaration.dropFirst("X-Vilox-Read-Lifetime:".count)
          .trimmingCharacters(in: .whitespaces)
        guard value == "connection" else { throw ViloxError.invalid("read lifetime") }
        connectionBoundRead = true
      }
    }
    let bytes = Data(body.prefix(size))
    let close = lines.contains { line in
      guard line.lowercased().hasPrefix("connection:") else { return false }
      return line.dropFirst("connection:".count).lowercased().split(separator: ",").contains {
        $0.trimmingCharacters(in: .whitespaces) == "close"
      }
    }
    let pureRead = ["/v2/observe", "/v2/candidate", "/v2/app-context"].contains(path)
    let traceHeaders = lines.dropFirst().filter { $0.lowercased().hasPrefix("x-vilox-trace-id:") }
    guard traceHeaders.count <= 1 else { throw ViloxError.invalid("trace header") }
    let traceId = traceHeaders.first.map { String($0.dropFirst("x-vilox-trace-id:".count)).trimmingCharacters(in: .whitespaces) } ?? ""
    guard traceId.utf8.count <= 240 else { throw ViloxError.invalid("trace header") }
    let tokenHeaders = lines.dropFirst().filter { $0.lowercased().hasPrefix("x-vilox-runner-token:") }
    guard tokenHeaders.count <= 1 else { throw ViloxError.invalid("access token header") }
    let accessToken = tokenHeaders.first.map {
      String($0.dropFirst("x-vilox-runner-token:".count)).trimmingCharacters(in: .whitespaces)
    }
    return Request(
      path: path, params: try jsonObject(bytes),
      connectionBoundRead: connectionBoundRead, keepAlive: !close && !pureRead,
      remaining: Data(body.dropFirst(size)), traceId: traceId, accessToken: accessToken)
  }

  private func object<T: Encodable>(_ value: T) throws -> [String: Any] {
    try jsonObject(JSONEncoder().encode(value))
  }

  private func hello(_ current: Runtime) throws -> [String: Any] {
    let networkFacts = NativeNetworkFacts.interfaces()
    return ["protocolVersion": "2.0.0", "deviceId": deviceId, "platform": "ios",
      "session": try object(current.session.status()), "capabilities": current.capabilities,
      "networkInterfaces": networkFacts]
  }

  private func currentRuntime(_ sessionId: String) throws -> Runtime {
    runtimeLock.lock()
    defer { runtimeLock.unlock() }
    guard runtime.session.id == sessionId else { throw ExecutionSession.Failure.changed }
    guard !opening else { throw ExecutionSession.Failure.stopping }
    return runtime
  }

  private func observationCode(_ error: ExecutionSession.Failure) -> String {
    switch error {
    case .changed: return "NATIVE_OBSERVATION_SESSION_CHANGED"
    case .stopping: return "NATIVE_OBSERVATION_SESSION_STOPPING"
    case .busy: return "NATIVE_OBSERVATION_BUSY"
    }
  }

  private func route(_ connection: Session, request: Request, requestStreamComplete: Bool) throws {
    // A wildcard listener is reachable from the whole LAN, so every request —
    // hello included — carries this preparation's token. Without the check a
    // passer-by could read the device inventory and drive the UI. A wildcard
    // runner whose preparation supplied no token refuses everything: it must
    // never be an open door. Loopback simulator listeners are unreachable off
    // the Mac kernel and skip the check entirely.
    if requiresAccessToken {
      guard access.configured, access.admits(request.accessToken) else {
        respond(connection, value: ["code": "NATIVE_ACCESS_DENIED"], status: 401)
        return
      }
    }
    do {
      switch request.path {
      case "/v2/hello":
        try validator.validate("NativeHelloRequest", request.params)
        guard try required(request.params, "deviceId") == deviceId else {
          throw ViloxError.invalid("device identity")
        }
        runtimeLock.lock()
        let current = runtime
        runtimeLock.unlock()
        respond(connection, value: try hello(current))
      case "/v2/session/status", "/v2/session/stop":
        try validator.validate("NativeSessionRequest", request.params)
        let current = try currentRuntime(required(request.params, "sessionId"))
        let value = request.path == "/v2/session/stop"
          ? try object(current.session.stop()) : try object(current.session.status())
        respond(connection, value: value)
      case "/v2/session/open":
        try validator.validate("NativeSessionRequest", request.params)
        try open(connection, replacing: required(request.params, "sessionId"))
      case "/v2/execute":
        try execute(connection, request: request)
      case "/v2/act":
        try validator.validate("NativeActRequest", request.params)
        let action = try JSONDecoder().decode(NativeActRequest.self, from: jsonBytes(request.params))
        let fingerprint = try jsonBytes(request.params)
        let started = DispatchTime.now().uptimeNanoseconds
        if !request.traceId.isEmpty { NSLog("Vilox execution_timing requestId=%@ stage=native.enqueued", request.traceId) }
        runtimeLock.lock()
        let current = runtime
        runtimeLock.unlock()
        DispatchQueue.main.async {
          let dequeued = DispatchTime.now().uptimeNanoseconds
          if !request.traceId.isEmpty { NSLog("Vilox execution_timing requestId=%@ stage=native.queue duration_ns=%llu", request.traceId, dequeued - started) }
          let task = current.session.beginAct(action, fingerprint: fingerprint, trace: request.traceId) { result in
            if !request.traceId.isEmpty { NSLog("Vilox execution_timing requestId=%@ stage=native.act duration_ns=%llu", request.traceId, DispatchTime.now().uptimeNanoseconds - dequeued) }
            do { self.respond(connection, value: try self.object(result)) }
            catch { connection.connection.cancel() }
          }
          if let task { current.executor.act(action, task: task, started: started) }
        }
      case "/v2/observe", "/v2/candidate", "/v2/app-context":
        try validator.validate(request.path == "/v2/observe" ? "NativeObservationRequest" : request.path == "/v2/candidate" ? "NativeCandidateRequest" : "NativeSessionRequest", request.params)
        if request.path == "/v2/candidate" {
          guard let selectors = request.params["selectors"] as? [[String: Any]],
                let fields = request.params["fields"] as? [String] else { throw ViloxError.invalid("candidate requirements required") }
          for selector in selectors {
            guard Set(fields).isSuperset(of: NativeSelector.readPlan(selector).nativeFields) else {
              throw ViloxError.invalid("selector fields required")
            }
          }
        }
        let current = try currentRuntime(required(request.params, "sessionId"))
        observe(connection, request: request, requestStreamComplete: requestStreamComplete,
                current: current)
      case "/v2/mjpeg":
        guard let fps = request.params["fps"] as? Int, let maxSide = request.params["maxSide"] as? Int,
              fps >= 1, fps <= 30, maxSide >= 64, maxSide <= 8192 else {
          throw ViloxError.invalid("mjpeg parameters")
        }
        mjpeg.add(connection.connection, fps: fps, maxSide: maxSide)
      default:
        respond(connection, value: ["code": "NATIVE_ENDPOINT_UNKNOWN"], status: 404)
      }
    } catch let error as ExecutionSession.Failure {
      if let method = NativeReadMethod(rawValue: String(request.path.split(separator: "/").last ?? "")) {
        respond(connection, value: ["code": observationCode(error), "method": method.rawValue], status: 409)
      } else {
        let controlCode = error == .changed ? "NATIVE_SESSION_CHANGED" : "NATIVE_SESSION_NOT_AVAILABLE"
        respond(connection, value: ["code": controlCode], status: 400)
      }
    } catch {
      if let method = NativeReadMethod(rawValue: String(request.path.split(separator: "/").last ?? "")) {
        respond(connection, value: ["code": "NATIVE_OBSERVATION_REQUEST_INVALID", "method": method.rawValue], status: 400)
      } else {
        respond(connection, value: ["code": "NATIVE_REQUEST_INVALID"], status: 400)
      }
    }
  }

  private func open(_ connection: Session, replacing sessionId: String) throws {
    runtimeLock.lock()
    guard !opening, runtime.session.id == sessionId, runtime.session.status().state == "stopped" else {
      runtimeLock.unlock()
      respond(connection, value: ["code": "NATIVE_SESSION_NOT_STOPPED"], status: 400)
      return
    }
    opening = true
    let previous = runtime
    runtimeLock.unlock()
    // Admission stays closed throughout handle disposal and replacement. A
    DispatchQueue.main.async {
      let selectedApp = previous.executor.close()
      do {
        let session = ExecutionSession()
        let executor = try NativeExecutor(session: session, config: self.config, restoringSelectedApp: selectedApp)
        let next = Runtime(session: session, executor: executor, capabilities: previous.capabilities)
        self.runtimeLock.lock()
        self.runtime = next
        self.opening = false
        self.runtimeLock.unlock()
        self.respond(connection, value: try self.hello(next))
      } catch {
        self.runtimeLock.lock()
        self.opening = false
        self.runtimeLock.unlock()
        self.respond(connection, value: ["code": "NATIVE_SESSION_OPEN_FAILED"], status: 503)
      }
    }
  }

  private func execute(_ connection: Session, request: Request) throws {
    let receivedAt = DispatchTime.now().uptimeNanoseconds
    let command: NativeCommand
    do {
      try validator.validate("NativeCommand", request.params)
      let operation = try required(request.params, "operation")
      guard let prefix = validator.operationPrefix(operation) else { throw ViloxError.invalid("operation") }
      try validator.validate(prefix + operation, request.params["params"] ?? NSNull())
      command = try JSONDecoder().decode(NativeCommand.self, from: jsonBytes(request.params))
    } catch {
      let params = request.params
      if let requestId = params["requestId"] as? String, !requestId.isEmpty, requestId.count <= 200,
         let sessionId = params["sessionId"] as? String, !sessionId.isEmpty, sessionId.count <= 200 {
        respond(connection, value: try object(NativeExecutionReply(requestId: requestId, sessionId: sessionId,
          status: "rejected", code: "NATIVE_REQUEST_INVALID", partial: nil)), status: 400)
      } else {
        respond(connection, value: ["code": "NATIVE_REQUEST_INVALID"], status: 400)
      }
      return
    }
    runtimeLock.lock()
    let current = runtime
    runtimeLock.unlock()
    let requestId = try required(request.params, "requestId")
    let sessionId = try required(request.params, "sessionId")
    let sequence = try required(request.params, "sequence")
    let queuedAt = DispatchTime.now().uptimeNanoseconds
    let deadline = ExecutionSession.deadline(started: receivedAt, timeoutMs: command.timeoutMs)
    let issueKind: XCTestIssueKind =
      ["launch", "activate", "terminate", "background"].contains(command.operation) ? .lifecycle : .command
    if !request.traceId.isEmpty { NSLog("Vilox execution_timing requestId=%@ stage=native.enqueued", request.traceId) }
    // XCTest reads are synchronous on this queue. Transport abandonment does
    // not finish their SDK work; admission must run behind that actual work,
    // rather than rejecting every later case while the old read drains.
    DispatchQueue.main.async {
      let started = DispatchTime.now().uptimeNanoseconds
      if !request.traceId.isEmpty { NSLog("Vilox execution_timing requestId=%@ stage=native.queue duration_ns=%llu", request.traceId, started - queuedAt) }
      switch current.session.begin(requestId: requestId, sessionId: sessionId, sequence: sequence,
                                   deadline: deadline, trace: request.traceId, kind: issueKind) {
      case .rejected(let reply):
        do { self.respond(connection, value: try self.object(reply)) }
        catch { connection.connection.cancel() }
      case .accepted(let task):
        // A disconnect loses only the response. A real outstanding mutation
        // still owns its slot and rejects competing inputs before effects.
        let previousTrace = Thread.current.threadDictionary["ViloxExecutionTrace"]
        Thread.current.threadDictionary["ViloxExecutionTrace"] = request.traceId
        defer {
          if let previousTrace { Thread.current.threadDictionary["ViloxExecutionTrace"] = previousTrace }
          else { Thread.current.threadDictionary.removeObject(forKey: "ViloxExecutionTrace") }
        }
        current.executor.execute(request.params, task: task) { reply in
          if !request.traceId.isEmpty { NSLog("Vilox execution_timing requestId=%@ stage=native.execute duration_ns=%llu", request.traceId, DispatchTime.now().uptimeNanoseconds - started) }
          do { self.respond(connection, value: try self.object(reply)) }
          catch { connection.connection.cancel() }
        }
      }
    }
  }

  private func observe(_ connection: Session, request: Request, requestStreamComplete: Bool,
                       current: Runtime) {
    let read = ReadRequest(connection.connection, requestStreamComplete: requestStreamComplete,
                           connectionBound: request.connectionBoundRead)
    let queuedAt = DispatchTime.now().uptimeNanoseconds
    DispatchQueue.main.async {
      let started = DispatchTime.now().uptimeNanoseconds
      let previousTrace = Thread.current.threadDictionary["ViloxExecutionTrace"]
      Thread.current.threadDictionary["ViloxExecutionTrace"] = request.traceId
      if !request.traceId.isEmpty { NSLog("Vilox execution_timing requestId=%@ stage=native.queue duration_ns=%llu", request.traceId, started - queuedAt) }
      defer {
        if let previousTrace { Thread.current.threadDictionary["ViloxExecutionTrace"] = previousTrace }
        else { Thread.current.threadDictionary.removeObject(forKey: "ViloxExecutionTrace") }
        if !request.traceId.isEmpty { NSLog("Vilox execution_timing requestId=%@ stage=native.read duration_ns=%llu", request.traceId, DispatchTime.now().uptimeNanoseconds - started) }
      }
      // A cancelled HTTP read may still be inside synchronous XCTest work.
      // Admit this read behind that actual work, without freeing its slot early.
      guard read.beginRead() else { return }
      let task: ExecutionSession.Task
      do { task = try current.session.beginRead(sessionId: required(request.params, "sessionId"),
                                                 trace: request.traceId) }
      catch let error as ExecutionSession.Failure {
        guard read.beginResponse() else { return }
        self.respond(connection, value: ["code": self.observationCode(error),
            "method": String(request.path.split(separator: "/").last ?? "")],
                     status: 409, completion: read.finish)
        return
      } catch {
        guard read.beginResponse() else { return }
        self.respond(connection, value: ["code": "NATIVE_OBSERVATION_REQUEST_INVALID",
            "method": String(request.path.split(separator: "/").last ?? "")],
                     status: 400, completion: read.finish)
        return
      }
      do { try current.session.checkActive(task) }
      catch {
        current.session.finishRead(task)
        guard read.beginResponse() else { return }
        self.respond(connection, value: ["code": "NATIVE_OBSERVATION_SESSION_STOPPING",
            "method": String(request.path.split(separator: "/").last ?? "")],
                     status: 409, completion: read.finish)
        return
      }
      let candidate = request.path == "/v2/candidate"
      let method: NativeReadMethod = request.path == "/v2/app-context" ? .appContext : candidate ? .candidate : .observe
      let response = current.session.withIssueOwner(task) {
        let captured = NativeObservationResponse.capture(method: method) {
          if method == .appContext {
            let value = try current.executor.appContext(followForeground: request.params["followForeground"] as? Bool ?? false)
            try self.validator.validate("NativeAppContext", value)
            return value
          }
          if candidate {
            guard let fields = request.params["fields"] as? [String],
                  let selectors = request.params["selectors"] as? [[String: Any]] else { throw ViloxError.invalid("candidate requirements required") }
            let value = try current.executor.candidate(fields: fields, selectors: selectors, followForeground: request.params["followForeground"] as? Bool ?? false, current: read.checkReading)
            try self.validator.validate("NativeCandidate", value)
            return value
          }
          return try current.executor.observe(projection: required(request.params, "projection"),
                                              fields: Set(request.params["fields"] as? [String] ?? []),
                                              followForeground: request.params["followForeground"] as? Bool ?? false)
        }
        // The SDK and serialization have returned. Release XCTest and map any
        // issue recorded by this read before response bytes can admit the next read.
        return current.session.finishRead(task, response: captured) ?? captured
      }
      guard read.beginResponse() else { return }
      self.sendObservation(connection, response: response, completion: read.finish)
    }
  }

  private func sendObservation(_ connection: Session, response: NativeObservationResponse, completion: @escaping () -> Void) {
    connection.connection.send(content: response.httpBytes, completion: .contentProcessed { error in
      if error != nil { NSLog("Vilox native diagnostic: NATIVE_OBSERVATION_TRANSPORT_FAILED") }
      completion()
    })
  }

  private func respond(
    _ session: Session, value: [String: Any], status: Int = 200,
    completion: (() -> Void)? = nil
  ) {
    let connection = session.connection
    let finish =
      completion ?? {
        if session.keepAlive {
          let pending = session.pending
          session.pending = Data()
          self.read(session, buffer: pending)
        } else {
          connection.cancel()
        }
      }
    guard let body = try? jsonBytes(value) else {
      finish()
      return
    }
    let reason = status == 200 ? "OK" : status == 400 ? "Bad Request" : status == 401 ? "Unauthorized" : status == 404 ? "Not Found" : status == 409 ? "Conflict" : "Service Unavailable"
    var out = Data(
      "HTTP/1.1 \(status) \(reason)\r\nContent-Type: application/json\r\nContent-Length: \(body.count)\r\nConnection: \(session.keepAlive ? "keep-alive" : "close")\r\n\r\n"
        .utf8)
    out.append(body)
    connection.send(
      content: out,
      completion: .contentProcessed { error in
        if error != nil { connection.cancel() } else { finish() }
      })
  }
}

private final class MJPEGClient {
  private static let queue = DispatchQueue(label: "dev.vilox.mobile.mjpeg.client")
  private let connection: NWConnection
  fileprivate let interval: TimeInterval
  private let maxSide: Int
  private var ready = false
  private var sending = false
  private var pending: Data?
  private var next = DispatchTime.now()

  init(_ connection: NWConnection, fps: Int, maxSide: Int) {
    self.connection = connection
    self.interval = 1 / Double(fps)
    self.maxSide = maxSide
  }

  func begin() {
    let header = Data("HTTP/1.1 200 OK\r\nContent-Type: multipart/x-mixed-replace; boundary=vilox\r\nCache-Control: no-store\r\nConnection: close\r\n\r\n".utf8)
    connection.send(content: header, completion: .contentProcessed { [weak self] error in
      guard let self else { return }
      Self.queue.async {
        if error != nil {
          self.connection.cancel()
          return
        }
        self.ready = true
        self.pump()
      }
    })
  }

  func due(_ now: DispatchTime) -> Bool {
    guard now >= next else { return false }
    next = now + interval
    return true
  }

  func enqueue(_ jpeg: Data) {
    Self.queue.async {
      self.pending = jpeg
      self.pump()
    }
  }

  func scaledJPEG(_ image: UIImage) -> Data? {
    guard let cg = image.cgImage, cg.width > 0, cg.height > 0 else { return nil }
    let longest = max(cg.width, cg.height)
    let scale = min(1, Double(maxSide) / Double(longest))
    let width = max(1, Int((Double(cg.width) * scale).rounded()))
    let height = max(1, Int((Double(cg.height) * scale).rounded()))
    let format = UIGraphicsImageRendererFormat.default()
    format.scale = 1
    format.opaque = true
    let renderer = UIGraphicsImageRenderer(size: CGSize(width: width, height: height), format: format)
    let scaled = renderer.image { _ in image.draw(in: CGRect(x: 0, y: 0, width: width, height: height)) }
    return scaled.jpegData(compressionQuality: 0.65)
  }

  func close() {
    Self.queue.async {
      self.pending = nil
      self.connection.cancel()
    }
  }

  private func pump() {
    guard ready, !sending, let pending else { return }
    self.pending = nil
    sending = true
    var frame = Data("--vilox\r\nContent-Type: image/jpeg\r\nContent-Length: \(pending.count)\r\n\r\n".utf8)
    frame.append(pending)
    frame.append(Data("\r\n".utf8))
    connection.send(content: frame, completion: .contentProcessed { [weak self] error in
      guard let self else { return }
      Self.queue.async {
        self.sending = false
        if error != nil {
          self.pending = nil
          self.connection.cancel()
          return
        }
        self.pump()
      }
    })
  }
}

private final class MJPEGStreamer {
  private let queue = DispatchQueue(label: "dev.vilox.mobile.mjpeg.capture")
  private var clients: [ObjectIdentifier: MJPEGClient] = [:]
  private var running = false
  private var epoch = 0
  private var frameSequence: UInt64 = 0

  func add(_ connection: NWConnection, fps: Int, maxSide: Int) {
    queue.async {
      let key = ObjectIdentifier(connection)
      let client = MJPEGClient(connection, fps: fps, maxSide: maxSide)
      self.clients[key] = client
      connection.stateUpdateHandler = { [weak self] state in
        switch state {
        case .failed, .cancelled:
          self?.remove(key)
        default:
          break
        }
      }
      client.begin()
      if !self.running {
        self.running = true
        self.epoch += 1
        self.capture(self.epoch)
      }
    }
  }

  func stop() {
    queue.async {
      self.running = false
      self.epoch += 1
      for client in self.clients.values { client.close() }
      self.clients.removeAll()
    }
  }

  private func remove(_ key: ObjectIdentifier) {
    queue.async {
      self.clients.removeValue(forKey: key)?.close()
      if self.clients.isEmpty {
        self.running = false
        self.epoch += 1
      }
    }
  }

  private func capture(_ token: Int) {
    guard token == epoch else { return }
    guard running, let interval = clients.values.map(\.interval).min() else {
      running = false
      return
    }
    let started = DispatchTime.now()
    // A live stream has no operation to fail: an unavailable frame is dropped
    // and the next interval captures again. The acquisition boundary converts
    // screenshot daemon failures — including the recorded-issue timeout —
    // into an error instead of letting them reach XCTest's verdict.
    frameSequence &+= 1
    let owner = XCTestIssueRegistry.shared.beginOwner(
      kind: .mjpegFrame, trace: "mjpeg:\(token):\(frameSequence)")
    let screenshot: XCUIScreenshot?
    do {
      screenshot = try XCTestIssueRegistry.shared.withOwner(owner) {
        try ViloxNativeEvents.mainScreenScreenshot()
      }
    } catch {
      screenshot = nil
    }
    let settlement = XCTestIssueRegistry.shared.settle(owner)
    if !settlement.hasIssues, let screenshot {
      let image = screenshot.image
      for client in clients.values where client.due(started) {
        if let jpeg = client.scaledJPEG(image) { client.enqueue(jpeg) }
      }
    }
    queue.asyncAfter(deadline: started + interval) { [weak self] in self?.capture(token) }
  }
}
