import Foundation
import Darwin
import Network
import XCTest

final class NativeServer {
  // This identifies the Runner process, not the device's kernel boot. Keep it
  // across HTTP reconnects and execution-session replacement; a new process
  // (including after device restart) must establish a new control lifetime.
  private static let physicalProcessGeneration = "ios-native-process:" + UUID().uuidString.lowercased()

  private struct Request {
    let path: String
    let params: [String: Any]
    let connectionBoundRead: Bool
    let keepAlive: Bool
    let remaining: Data
    let traceId: String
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
  private let controls = DispatchQueue(label: "dev.vilox.mobile.control", attributes: .concurrent)
  private let runtimeLock = NSLock()
  private var runtime: Runtime
  private var opening = false
  private let lifetimeLock = NSLock()
  private var stopped = false
  private var stopWaiter: CheckedContinuation<Void, Never>?
  private let packetCaptureLock = NSLock()
  private var packetCapture: NativePacketCapture?
  private var captureControlInFlight = false
  private var captureLane: (Runtime, ExecutionSession.Task)?
  private var pendingCaptureForeground: [(PacketCaptureHandoff, (Result<String?, Error>) -> Void)] = []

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
    // The Go adapter supplies either simulator loopback or the actual paired
    // CoreDevice tunnel address. Never bind a guessed host or every interface.
    guard listenHost != "0.0.0.0", listenHost != "::",
          IPv4Address(listenHost) != nil || IPv6Address(listenHost) != nil else {
      throw ViloxError.invalid("explicit debug carrier address required")
    }
    guard let rawPort = config["port"] as? Int, rawPort >= 0, rawPort <= 65535,
      let port = NWEndpoint.Port(rawValue: UInt16(rawPort))
    else { throw ViloxError.invalid("port") }
    params.requiredLocalEndpoint = .hostPort(host: NWEndpoint.Host(listenHost), port: port)
    listener = try NWListener(using: params)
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
    return Request(
      path: path, params: try jsonObject(bytes),
      connectionBoundRead: connectionBoundRead, keepAlive: !close && !pureRead,
      remaining: Data(body.dropFirst(size)), traceId: traceId)
  }

  private func object<T: Encodable>(_ value: T) throws -> [String: Any] {
    try jsonObject(JSONEncoder().encode(value))
  }

  private enum NetworkInterfacesUnavailable: Error { case unavailable }

  private func networkInterfaces() throws -> [[String: Any]] {
    var head: UnsafeMutablePointer<ifaddrs>?
    guard getifaddrs(&head) == 0 else { throw NetworkInterfacesUnavailable.unavailable }
    defer { if let head { freeifaddrs(head) } }
    var result: [[String: Any]] = []
    var cursor = head
    while let entry = cursor {
      let interface = entry.pointee
      cursor = interface.ifa_next
      guard interface.ifa_flags & UInt32(IFF_UP) != 0,
            interface.ifa_flags & UInt32(IFF_LOOPBACK) == 0,
            let address = interface.ifa_addr else { continue }
      let family = Int32(address.pointee.sa_family)
      guard family == AF_INET || family == AF_INET6 else { continue }
      let bytes: [UInt8]
      if family == AF_INET {
        var value = UnsafeRawPointer(address).assumingMemoryBound(to: sockaddr_in.self).pointee.sin_addr
        bytes = withUnsafeBytes(of: &value) { Array($0) }
        guard !bytes.allSatisfy({ $0 == 0 }), bytes[0] != 127,
              bytes[0] & 0xf0 != 0xe0, !(bytes[0] == 169 && bytes[1] == 254) else { continue }
      } else {
        let value = UnsafeRawPointer(address).assumingMemoryBound(to: sockaddr_in6.self).pointee
        var raw = value.sin6_addr
        bytes = withUnsafeBytes(of: &raw) { Array($0) }
        // The public address has no zone identifier. Scoped/link-local addresses
        // cannot authorize an endpoint on an unexpressed interface scope.
        guard value.sin6_scope_id == 0, !bytes.allSatisfy({ $0 == 0 }), bytes[0] != 0xff,
              !(bytes[0] == 0xfe && bytes[1] & 0xc0 == 0x80),
              !(bytes.dropLast().allSatisfy({ $0 == 0 }) && bytes.last == 1) else { continue }
      }
      guard let name = interface.ifa_name, let mask = interface.ifa_netmask else { throw NetworkInterfacesUnavailable.unavailable }
      let maskBytes: [UInt8]
      if family == AF_INET {
        var value = UnsafeRawPointer(mask).assumingMemoryBound(to: sockaddr_in.self).pointee.sin_addr
        maskBytes = withUnsafeBytes(of: &value) { Array($0) }
      } else {
        var value = UnsafeRawPointer(mask).assumingMemoryBound(to: sockaddr_in6.self).pointee.sin6_addr
        maskBytes = withUnsafeBytes(of: &value) { Array($0) }
      }
      var prefixLength = 0
      var sawZero = false
      for byte in maskBytes {
        for shift in (0..<8).reversed() {
          if byte & (UInt8(1) << shift) == 0 { sawZero = true }
          else {
            guard !sawZero else { throw NetworkInterfacesUnavailable.unavailable }
            prefixLength += 1
          }
        }
      }
      let textCapacity = Int(INET6_ADDRSTRLEN)
      var text = [CChar](repeating: 0, count: textCapacity)
      let converted = bytes.withUnsafeBytes { raw in
        inet_ntop(family, raw.baseAddress, &text, socklen_t(textCapacity)) != nil
      }
      guard converted else { throw NetworkInterfacesUnavailable.unavailable }
      result.append(["name": String(cString: name), "address": String(cString: text), "prefixLength": prefixLength])
    }
    return result
  }

  private func hello(_ current: Runtime) throws -> [String: Any] {
    let networkFacts: [String: Any]
    do {
      networkFacts = ["status": "available", "interfaces": try networkInterfaces()]
    } catch is NetworkInterfacesUnavailable {
      networkFacts = ["status": "unavailable", "interfaces": [],
        "errorCode": "NATIVE_NETWORK_INTERFACES_UNAVAILABLE"]
    }
    var value: [String: Any] = ["protocolVersion": "2.0.0", "deviceId": deviceId, "platform": "ios",
      "session": try object(current.session.status()), "capabilities": current.capabilities,
      "networkInterfaces": networkFacts]
    #if !targetEnvironment(simulator)
    value["bootIdentity"] = Self.physicalProcessGeneration
    #endif
    return value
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
    do {
      switch request.path {
      case let path where path.hasPrefix("/v2/network-capture/"):
        let capture = try captureController()
        let method = String(path.dropFirst("/v2/network-capture/".count))
        try capture.handle(method, params: request.params) { result in
          switch result {
          case .success(let value):
            do {
              let output = method == "configuration-restore" ? "NativeIOSConfigurationRestoreResult" : method == "routing" ? "NativeNetworkCaptureRoutingResult" : (method == "events" || method == "source-events") ? "NativeNetworkCaptureEventsResult" : method == "source-observe" ? "NativeIOSPacketSourceObserveResult" : method == "source-fence" ? "NativeIOSPacketSourceFenceResult" : "NativeNetworkCaptureResult"
              try self.validator.validate(output, value)
              self.respond(connection, value: value)
            } catch { self.respond(connection, value: ["code": "IOS_PACKET_RESULT_CONTRACT_INVALID"], status: 409) }
          case .failure(let error): self.respond(connection, value: ["code": self.captureErrorCode(error)], status: 409)
          }
        }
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
          let task = current.session.beginAct(action, fingerprint: fingerprint) { result in
            if !request.traceId.isEmpty { NSLog("Vilox execution_timing requestId=%@ stage=native.act duration_ns=%llu", request.traceId, DispatchTime.now().uptimeNanoseconds - dequeued) }
            do { self.respond(connection, value: try self.object(result)) }
            catch { connection.connection.cancel() }
          }
          if let task { current.executor.act(action, task: task, started: started) }
        }
      case "/v2/act/query":
        try validator.validate("NativeActQuery", request.params)
        let query = try JSONDecoder().decode(NativeActQuery.self, from: jsonBytes(request.params))
        let current = try currentRuntime(query.sessionId)
        try current.session.queryAct(sessionId: query.sessionId, actionId: query.actionId, waitMs: query.waitMs ?? 0) { result in
          do { self.respond(connection, value: try self.object(result)) }
          catch { connection.connection.cancel() }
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
      if request.path.hasPrefix("/v2/network-capture/") {
        respond(connection, value: ["code": captureErrorCode(error)], status: 409)
      } else if let method = NativeReadMethod(rawValue: String(request.path.split(separator: "/").last ?? "")) {
        respond(connection, value: ["code": "NATIVE_OBSERVATION_REQUEST_INVALID", "method": method.rawValue], status: 400)
      } else {
        respond(connection, value: ["code": "NATIVE_REQUEST_INVALID"], status: 400)
      }
    }
  }

  private func captureErrorCode(_ error: Error) -> String {
    if case ViloxError.invalid(let code) = error { return code }
    return "IOS_PACKET_CAPTURE_UNRESOLVED"
  }

  private func captureController() throws -> NativePacketCapture {
    packetCaptureLock.lock()
    defer { packetCaptureLock.unlock() }
    if let packetCapture { return packetCapture }
    let value = try NativePacketCapture(config: config, validator: validator, foreground: captureForeground, restore: captureRestore)
    packetCapture = value
    return value
  }

  private func captureForeground(_ handoff: PacketCaptureHandoff, completion: @escaping (Result<String?, Error>) -> Void) {
    DispatchQueue.main.async {
      if self.captureLane != nil {
        self.pendingCaptureForeground.append((handoff, completion)); return
      }
      do {
        self.runtimeLock.lock()
        let current = self.runtime
        let opening = self.opening || self.captureControlInFlight
        self.runtimeLock.unlock()
        guard !opening, self.captureLane == nil else { throw ExecutionSession.Failure.busy }
        let task = try current.session.beginCaptureControl(requestId: handoff.id)
        self.captureLane = (current, task)
        self.runtimeLock.lock(); self.captureControlInFlight = true; self.runtimeLock.unlock()
        do {
          let journal = try CaptureJournal()
          guard try journal.foregroundRecord(handoff.id) == nil else { throw ViloxError.invalid("IOS_PACKET_FOREGROUND_REQUEST_UNSETTLED") }
          var candidates = (self.config["allowedApps"] as? [String] ?? []) + (self.config["systemConfigurationApps"] as? [String] ?? []) + [PacketCapture.agentBundle, "com.apple.Preferences"]
          candidates = Array(Set(candidates))
          var previous: [String] = []
          for candidate in candidates {
            do { if try ViloxNativeEvents.foreground(for: XCUIApplication(bundleIdentifier: candidate)).boolValue { previous.append(candidate) } }
            catch { NSLog("Vilox native diagnostic: IOS_PACKET_FOREGROUND_CONTEXT_PARTIAL") }
          }
          if previous.isEmpty {
            do {
              if try ViloxNativeEvents.foreground(for: XCUIApplication(bundleIdentifier: "com.apple.springboard")).boolValue { previous = ["com.apple.springboard"] }
            } catch { NSLog("Vilox native diagnostic: IOS_PACKET_FOREGROUND_CONTEXT_UNKNOWN") }
          }
          let restoreBundle = previous.count == 1 ? previous[0] : nil
          var record = PacketForegroundRecord(handoff: handoff, restoreBundleId: restoreBundle, stage: "activating",
            activationDispatched: nil, activationConfirmed: nil, restoreDispatched: nil, restoreConfirmed: nil, observedAt: PacketCapture.now())
          try journal.saveForeground(record) // durable original input identity before SDK dispatch
          try current.session.checkCaptureControl(task)
          let effect = try ViloxNativeEvents.lifecycle("activateApp", application: XCUIApplication(bundleIdentifier: PacketCapture.agentBundle), timeout: 10)
          record.activationDispatched = effect["dispatched"] as? Bool
          record.activationConfirmed = effect["confirmed"] as? Bool
          record.stage = record.activationConfirmed == true ? "activated" : "activation_unresolved"
          record.observedAt = PacketCapture.now()
          try journal.saveForeground(record)
          guard record.activationDispatched == true, record.activationConfirmed == true else { throw ViloxError.invalid("IOS_PACKET_AGENT_FOREGROUND_UNCONFIRMED") }
          journal.signalForegroundCommand()
          completion(.success(record.restoreBundleId))
        } catch {
          do { try self.finishCaptureForegroundControl(handoff, current: current, task: task) }
          catch { NSLog("Vilox native diagnostic: IOS_PACKET_FOREGROUND_FINALIZATION_FAILED %@", String(describing: error)) }
          throw error
        }
      } catch { completion(.failure(error)) }
    }
  }

  private func finishCaptureForegroundControl(_ handoff: PacketCaptureHandoff, current: Runtime, task: ExecutionSession.Task) throws {
    guard let (owner, active) = captureLane, owner.session === current.session, active === task, task.requestId == handoff.id else {
      throw ViloxError.invalid("IOS_PACKET_FOREGROUND_LANE_LOST")
    }
    try current.session.checkCaptureControl(task)
    current.session.finishCaptureControl(task); captureLane = nil
    runtimeLock.lock(); captureControlInFlight = false; runtimeLock.unlock()
    defer {
      if !pendingCaptureForeground.isEmpty {
        let next = pendingCaptureForeground.removeFirst()
        captureForeground(next.0, completion: next.1)
      }
    }
    guard !pendingCaptureForeground.contains(where: { $0.0.id == handoff.id }) else {
      throw ViloxError.invalid("IOS_PACKET_FOREGROUND_REQUEST_UNSETTLED")
    }
    try CaptureJournal().finishForegroundControl(handoff)
  }

  private func captureRestore(_ handoff: PacketCaptureHandoff, previous: String?, completion: @escaping (Error?) -> Void) {
    DispatchQueue.main.async {
      guard let (current, task) = self.captureLane, task.requestId == handoff.id else { completion(ViloxError.invalid("IOS_PACKET_FOREGROUND_LANE_LOST")); return }
      var failure: Error?
      do {
        let journal = try CaptureJournal()
        guard var record = try journal.foregroundRecord(handoff.id), record.restoreBundleId == previous else {
          throw ViloxError.invalid("IOS_PACKET_FOREGROUND_RESTORE_TARGET_CHANGED")
        }
        if let previous {
          record.stage = "restoring"; record.observedAt = PacketCapture.now(); try journal.saveForeground(record)
          try current.session.checkCaptureControl(task)
          if previous == PacketCapture.agentBundle {
            record.restoreConfirmed = try ViloxNativeEvents.foreground(for: XCUIApplication(bundleIdentifier: previous)).boolValue
          } else {
            let application = XCUIApplication(bundleIdentifier: previous)
            guard application.state == .runningBackground || application.state == .runningForeground else { throw ViloxError.invalid("IOS_PACKET_RESTORE_APP_NOT_RUNNING") }
            let effect = try ViloxNativeEvents.lifecycle("activateApp", application: application, timeout: 10)
            record.restoreDispatched = effect["dispatched"] as? Bool
            record.restoreConfirmed = effect["confirmed"] as? Bool
          }
          record.stage = record.restoreConfirmed == true ? "restored" : "restore_unresolved"
          record.observedAt = PacketCapture.now(); try journal.saveForeground(record)
          guard record.restoreConfirmed == true else { throw ViloxError.invalid("IOS_PACKET_FOREGROUND_RESTORE_UNCONFIRMED") }
        } else {
          record.stage = "return_unknown"; record.observedAt = PacketCapture.now()
          try journal.saveForeground(record)
        }
      } catch { failure = error }
      // NativePacketCapture joins its watcher before invoking restore. Release
      // this exact input lane and persist its terminal fact before replying.
      do { try self.finishCaptureForegroundControl(handoff, current: current, task: task) }
      catch {
        NSLog("Vilox native diagnostic: IOS_PACKET_FOREGROUND_FINALIZATION_FAILED %@", String(describing: error))
        if failure == nil { failure = error }
      }
      completion(failure)
    }
  }

  private func open(_ connection: Session, replacing sessionId: String) throws {
    runtimeLock.lock()
    guard !opening, !captureControlInFlight, runtime.session.id == sessionId, runtime.session.status().state == "stopped" else {
      runtimeLock.unlock()
      respond(connection, value: ["code": "NATIVE_SESSION_NOT_STOPPED"], status: 400)
      return
    }
    opening = true
    let previous = runtime
    runtimeLock.unlock()
    // Admission stays closed throughout handle disposal and replacement. A
    // restart_required runtime cannot enter this path: its Runner must exit.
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
      try validator.validate("input:" + required(request.params, "operation"), request.params["params"] ?? NSNull())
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
    if !request.traceId.isEmpty { NSLog("Vilox execution_timing requestId=%@ stage=native.enqueued", request.traceId) }
    // XCTest reads are synchronous on this queue. Transport abandonment does
    // not finish their SDK work; admission must run behind that actual work,
    // rather than rejecting every later case while the old read drains.
    DispatchQueue.main.async {
      let started = DispatchTime.now().uptimeNanoseconds
      if !request.traceId.isEmpty { NSLog("Vilox execution_timing requestId=%@ stage=native.queue duration_ns=%llu", request.traceId, started - queuedAt) }
      switch current.session.begin(requestId: requestId, sessionId: sessionId, sequence: sequence, deadline: deadline) {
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
      do { task = try current.session.beginRead(sessionId: required(request.params, "sessionId")) }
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
      let response = NativeObservationResponse.capture(method: method) {
        if method == .appContext {
          let value = try current.executor.appContext()
          try self.validator.validate("NativeAppContext", value)
          return value
        }
        if candidate {
          guard let fields = request.params["fields"] as? [String],
                let selectors = request.params["selectors"] as? [[String: Any]] else { throw ViloxError.invalid("candidate requirements required") }
          let value = try current.executor.candidate(fields: fields, selectors: selectors, current: read.checkReading)
          try self.validator.validate("NativeCandidate", value)
          return value
        }
        return try current.executor.observe(projection: required(request.params, "projection"),
                                            fields: Set(request.params["fields"] as? [String] ?? []))
      }
      // The SDK and serialization have returned. Release XCTest before any
      // response bytes can admit the caller's next read on the control queue.
      current.session.finishRead(task)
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
    let reason = status == 200 ? "OK" : status == 400 ? "Bad Request" : status == 404 ? "Not Found" : status == 409 ? "Conflict" : "Service Unavailable"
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
