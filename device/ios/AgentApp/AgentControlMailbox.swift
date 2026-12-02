import Foundation
import SwiftUI
import Darwin

// CoreDevice's paired, exact-App container service is the authentication
// boundary. A URL only selects bytes already delivered to this private inbox.
@MainActor
final class AgentControlMailbox {
  private struct Operation: Codable {
    let request: IOSAgentControlRequest
    let fingerprint: String
    var response: IOSAgentControlResponse?
  }
  private struct Owner: Codable {
    let bootstrap: IOSAgentControlBootstrap
    let hash: String
    var closed: Bool
    var terminalResponse: IOSAgentControlResponse?
  }
  static func directory() throws -> URL {
    let root = try FileManager.default.url(for: .applicationSupportDirectory, in: .userDomainMask,
      appropriateFor: nil, create: true).appendingPathComponent("ViloxControl", isDirectory: true)
    try FileManager.default.createDirectory(at: root, withIntermediateDirectories: true,
      attributes: [.posixPermissions: 0o700, .protectionKey: FileProtectionType.completeUntilFirstUserAuthentication])
    return root
  }

  private let controller: TunnelController
  private let incarnation = UUID().uuidString.lowercased()
  private var active: String?
  private var selectedWake: URL?
  private var capture: PacketCaptureControl?

  init(controller: TunnelController) { self.controller = controller }

  func becameActive() {
    guard UIApplication.shared.applicationState == .active else { return }
    if let selectedWake {
      self.selectedWake = nil
      open(selectedWake)
      return
    }
    do {
      guard let request = try read("wake.json", IOSAgentControlRequest.self) else { return }
      let locator = Self.locator(request.bootstrap.controlPreparationId, request.requestId)
      try accept(request, locator: locator)
      try removeWake()
    } catch { controller.controlFailure(error) }
  }

  private func read<T: Decodable>(_ name: String, _ type: T.Type) throws -> T? {
    let file = try Self.directory().appendingPathComponent(name)
    guard FileManager.default.fileExists(atPath: file.path) else { return nil }
    return try JSONDecoder().decode(type, from: Data(contentsOf: file))
  }

  private func save<T: Encodable>(_ name: String, _ value: T) throws {
    let root = try Self.directory(), file = root.appendingPathComponent(name)
    try PacketCapture.bytes(value).write(to: file, options: [.atomic, .completeFileProtectionUntilFirstUserAuthentication])
    let fd = Darwin.open(file.path, O_RDONLY)
    guard fd >= 0 else { throw POSIXError(.EIO) }
    defer { Darwin.close(fd) }
    guard fsync(fd) == 0, chmod(file.path, 0o600) == 0 else { throw POSIXError(.EIO) }
    let dir = Darwin.open(root.path, O_RDONLY)
    guard dir >= 0 else { throw POSIXError(.EIO) }
    defer { Darwin.close(dir) }
    guard fsync(dir) == 0 else { throw POSIXError(.EIO) }
  }

  private static func locator(_ preparation: String, _ request: String) -> String {
    PacketCapture.sha256(Data(preparation.utf8)) + "-" + PacketCapture.sha256(Data(request.utf8))
  }

  private func removeWake() throws {
    let file = try Self.directory().appendingPathComponent("wake.json")
    if FileManager.default.fileExists(atPath: file.path) { try FileManager.default.removeItem(at: file) }
  }

  private func identity(_ bootstrap: IOSAgentControlBootstrap) throws -> IOSPacketTunnelSourceIdentity {
    try PacketCapture.validateDelivery(bootstrap.delivery, agent: .main)
    let installed = try CaptureState().installation()
    return IOSPacketTunnelSourceIdentity(delivery: bootstrap.delivery, configurationId: installed.configurationId,
      appGroupId: PacketCapture.group, ownerEpoch: installed.ownerEpoch)
  }

  func open(_ url: URL) {
    do {
      guard url.scheme == "vilox-agent-control", url.host == "wake",
            url.query == nil, url.fragment == nil else { throw ViloxError.invalid("IOS_AGENT_CONTROL_WAKE_INVALID") }
      let parts = url.pathComponents.filter { $0 != "/" }
      guard parts.count == 2, parts.allSatisfy({ $0.count == 64 && $0.allSatisfy({ $0.isHexDigit && !$0.isUppercase }) }) else {
        throw ViloxError.invalid("IOS_AGENT_CONTROL_LOCATOR_INVALID")
      }
      guard UIApplication.shared.applicationState == .active else { selectedWake = url; return }
      let locator = parts.joined(separator: "-")
      guard let request = try read("in-" + locator + ".json", IOSAgentControlRequest.self),
            PacketCapture.sha256(Data(request.bootstrap.controlPreparationId.utf8)) == parts[0],
            PacketCapture.sha256(Data(request.requestId.utf8)) == parts[1] else {
        throw ViloxError.invalid("IOS_AGENT_CONTROL_REQUEST_MISSING")
      }
      try accept(request, locator: locator)
      try removeWake()
    } catch { controller.controlFailure(error) }
  }

  private func accept(_ request: IOSAgentControlRequest, locator: String) throws {
    guard let schema = Bundle.main.url(forResource: "schema", withExtension: "json") else {
      throw ViloxError.invalid("IOS_AGENT_CONTROL_SCHEMA_MISSING")
    }
    let validator = try SchemaValidator(url: schema)
    try validator.validate("IOSAgentControlRequest", jsonObject(PacketCapture.bytes(request)))
    guard PacketCapture.sha256(try PacketCapture.bytes(request.bootstrap)) == request.bootstrapSHA256,
          PacketCapture.sha256(Data(request.payloadJson.utf8)) == request.payloadSHA256 else {
      throw ViloxError.invalid("IOS_AGENT_CONTROL_BYTES_CHANGED")
    }
    let source = try identity(request.bootstrap)
    let operationName = "op-" + locator + ".json"
    let fingerprint = PacketCapture.sha256(try PacketCapture.bytes(request))
    if let original = try read(operationName, Operation.self) {
      guard original.fingerprint == fingerprint else { throw ViloxError.invalid("IOS_AGENT_CONTROL_REQUEST_ID_REUSED") }
      if let response = original.response {
        try save("out-" + locator + ".json", response)
        return
      }
      throw ViloxError.invalid("IOS_AGENT_CONTROL_OPERATION_RUNNING")
    }
    guard active == nil else { throw ViloxError.invalid("IOS_AGENT_CONTROL_FOREGROUND_BUSY") }
    let owner = try read("owner.json", Owner.self)
    if request.method == "hello" {
      if let owner {
        let same = try PacketCapture.same(owner.bootstrap, request.bootstrap)
        if owner.hash != request.bootstrapSHA256 || !same { capture = nil }
      }
      try save("owner.json", Owner(bootstrap: request.bootstrap, hash: request.bootstrapSHA256, closed: false))
    } else {
      guard let owner else { throw ViloxError.invalid("IOS_AGENT_CONTROL_BOOTSTRAP_REQUIRED") }
      guard !owner.closed else { throw ViloxError.invalid("IOS_AGENT_CONTROL_CLOSED") }
      guard owner.hash == request.bootstrapSHA256,
            try PacketCapture.same(owner.bootstrap, request.bootstrap) else {
        throw ViloxError.invalid("IOS_AGENT_CONTROL_OWNER_CHANGED")
      }
    }
    try save(operationName, Operation(request: request, fingerprint: fingerprint))
    active = locator
    try respond(request, locator: locator, source: source, state: "pending", quiescent: false)
    do {
      if request.method == "hello" {
        try finish(request, locator: locator, source: source, result: ["networkInterfaces": NativeNetworkFacts.interfaces()])
        return
      }
      if request.method == "close" {
        let terminal = try responseValue(request, source: source, state: "completed", quiescent: true,
          result: ["frontier": []])
        let closedOwner = Owner(bootstrap: request.bootstrap, hash: request.bootstrapSHA256, closed: true,
          terminalResponse: terminal)
        try save("owner-" + request.bootstrapSHA256 + "-closed.json", closedOwner)
        try save("owner.json", closedOwner)
        try finish(request, locator: locator, response: terminal)
        return
      }
      let config: [String: Any] = ["deviceId": request.bootstrap.deviceId,
        "preparationId": request.bootstrap.controlPreparationId,
        "controlBootstrapSHA256": request.bootstrapSHA256]
      capture = try PacketCaptureControl(config: config, validator: validator) { [weak self] command, completion in
        Task { @MainActor in
          guard let self else {
            completion(.failure(ViloxError.invalid("IOS_AGENT_CONTROL_OWNER_LOST")))
            return
          }
          guard UIApplication.shared.applicationState == .active, self.active == locator else {
            completion(.failure(ViloxError.invalid("IOS_AGENT_CONTROL_NOT_FOREGROUND")))
            return
          }
          do {
            completion(.success(try await self.controller.perform(command)))
          } catch {
            completion(.failure(error))
          }
        }
      }
      do {
        try capture!.handle(request.method, params: jsonObject(Data(request.payloadJson.utf8))) { [weak self] outcome in
          Task { @MainActor in
            guard let self else { return }
            do {
              switch outcome {
              case .success(let result):
                try self.finish(request, locator: locator, source: source, result: result)
              case .failure(let error):
                try self.fail(request, locator: locator, source: source, error: error)
              }
            } catch { self.controller.controlFailure(error) }
          }
        }
      } catch {
        try fail(request, locator: locator, source: source, error: error)
      }
    } catch {
      try fail(request, locator: locator, source: source, error: error)
    }
  }

  private func responseValue(_ request: IOSAgentControlRequest, source: IOSPacketTunnelSourceIdentity,
                             state: String, quiescent: Bool, result: [String: Any] = [:], error: String = "") throws -> IOSAgentControlResponse {
    IOSAgentControlResponse(protocolVersion: "1", controlPreparationId: request.bootstrap.controlPreparationId,
      deviceId: request.bootstrap.deviceId, bootstrapSHA256: request.bootstrapSHA256, requestId: request.requestId,
      nonce: request.nonce, payloadSHA256: request.payloadSHA256, agentIncarnationId: incarnation, sourceIdentity: source,
      state: state, quiescent: quiescent, observedAt: PacketCapture.now(),
      resultJson: String(decoding: try jsonBytes(result), as: UTF8.self), errorCode: error)
  }

  private func respond(_ request: IOSAgentControlRequest, locator: String, source: IOSPacketTunnelSourceIdentity,
                       state: String, quiescent: Bool, result: [String: Any] = [:], error: String = "") throws {
    try save("out-" + locator + ".json", responseValue(request, source: source, state: state,
      quiescent: quiescent, result: result, error: error))
  }

  private func finish(_ request: IOSAgentControlRequest, locator: String, source: IOSPacketTunnelSourceIdentity,
                      result: [String: Any]) throws {
    try finish(request, locator: locator, response: responseValue(request, source: source,
      state: "completed", quiescent: true, result: result))
  }

  private func finish(_ request: IOSAgentControlRequest, locator: String, response: IOSAgentControlResponse) throws {
    guard var op = try read("op-" + locator + ".json", Operation.self) else {
      throw ViloxError.invalid("IOS_AGENT_CONTROL_OPERATION_MISSING")
    }
    op.response = response
    try save("op-" + locator + ".json", op)
    if active == locator { active = nil }
    try save("out-" + locator + ".json", response)
  }

  private func fail(_ request: IOSAgentControlRequest, locator: String, source: IOSPacketTunnelSourceIdentity,
                    error: Error) throws {
    let code: String
    if case ViloxError.invalid(let value) = error { code = value }
    else { code = "IOS_AGENT_CONTROL_FAILED" }
    let response = try responseValue(request, source: source, state: "failed", quiescent: true, error: code)
    guard var op = try read("op-" + locator + ".json", Operation.self) else {
      throw ViloxError.invalid("IOS_AGENT_CONTROL_OPERATION_MISSING")
    }
    op.response = response
    try save("op-" + locator + ".json", op)
    if active == locator { active = nil }
    try save("out-" + locator + ".json", response)
    controller.controlFailure(error)
  }
}
