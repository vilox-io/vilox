import Foundation
import Darwin

// The Agent and PacketTunnel are separate processes. They share exactly one
// current capture record; a new capture replaces it and a tunnel stop ends it.
final class CaptureState {
  struct Record: Codable {
    let controlBootstrapSHA256: String
    let owner: NativeNetworkCaptureOwner
    let plan: IOSPacketTunnelPlan
    let planHash: String
    var token: String?
    var state: String
    var permission: String
    var providerRunId: String?
    var packetPumpState: String
    var carrierState: String
    var systemVPNStatus: String
    var osStatusObservedAt: String?
    var observedAt: String
    var configurationHash: String?
    var configurationPresence: String
    var configurationObservedAt: String?
    var consentRequestId: String?
    var consentState: String
    var stopRequestId: String?
    var stopReason: String?
    var error: String?
    var events: [PacketCaptureEvent]

    mutating func event(_ kind: String, detail: String? = nil) {
      let at = PacketCapture.now()
      events.append(PacketCaptureEvent(sequence: events.count + 1, at: at, kind: kind, detail: detail))
      observedAt = at
    }

    func result(requestId: String? = nil, kind: String? = nil, operationState: String? = nil) throws -> [String: Any] {
      let lease: [String: Any]
      if let configurationHash {
        lease = ["leaseId": plan.configurationLeaseId, "networkSessionId": owner.networkSessionId,
          "configurationId": plan.sourceIdentity.configurationId, "baselineHash": plan.configurationBaselineHash,
          "state": "retained-inactive", "configurationHash": configurationHash,
          "observedAt": configurationObservedAt ?? observedAt]
      } else {
        lease = ["leaseId": plan.configurationLeaseId, "networkSessionId": owner.networkSessionId,
          "configurationId": plan.sourceIdentity.configurationId, "baselineHash": plan.configurationBaselineHash,
          "state": "not-acquired"]
      }
      var facts: [String: Any] = ["sourceIdentity": try jsonObject(PacketCapture.bytes(plan.sourceIdentity)),
        "systemVPNStatus": systemVPNStatus, "journalObservedAt": observedAt,
        "packetPumpState": packetPumpState, "carrierState": carrierState,
        "configurationRestored": false, "configurationPresence": configurationPresence,
        "configurationLease": lease]
      if let providerRunId { facts["providerRunId"] = providerRunId }
      if let osStatusObservedAt { facts["osStatusObservedAt"] = osStatusObservedAt }
      if let configurationObservedAt { facts["configurationObservedAt"] = configurationObservedAt }
      if let stopReason { facts["stopReason"] = stopReason }
      var value: [String: Any] = ["protocolVersion": "2.0.0", "deviceId": owner.deviceId,
        "preparationId": owner.preparationId, "networkSessionId": owner.networkSessionId,
        "routeId": owner.routeId, "captureId": owner.captureId, "generation": owner.generation,
        "state": state, "planHash": planHash, "actualApps": [],
        "tunClosed": packetPumpState == "closed" || packetPumpState == "retired",
        "producersRetired": packetPumpState == "closed" || packetPumpState == "retired",
        "eventHighWatermark": String(events.count), "platform": "ios",
        "appScopeApplied": false, "permission": permission, "iosPacketTunnel": facts]
      var consent: [String: Any] = ["state": consentState]
      if let consentRequestId { consent["requestId"] = consentRequestId }
      value["systemConsent"] = consent
      if let error { value["error"] = error }
      if let requestId, let kind, let operationState {
        value["operation"] = ["requestId": requestId, "kind": kind, "state": operationState]
      }
      return value
    }
  }

  let root: URL
  private let processLock = NSLock()

  init() throws {
    guard let container = FileManager.default.containerURL(forSecurityApplicationGroupIdentifier: PacketCapture.group) else {
      throw ViloxError.invalid("IOS_PACKET_APP_GROUP_UNAVAILABLE")
    }
    root = container.appendingPathComponent("Library", isDirectory: true)
      .appendingPathComponent("Application Support", isDirectory: true)
      .appendingPathComponent("ViloxCapture", isDirectory: true)
    try FileManager.default.createDirectory(at: root, withIntermediateDirectories: true,
      attributes: [.posixPermissions: 0o700, .protectionKey: FileProtectionType.completeUntilFirstUserAuthentication])
  }

  private func locked<T>(_ operation: () throws -> T) throws -> T {
    processLock.lock()
    defer { processLock.unlock() }
    let fd = Darwin.open(root.appendingPathComponent(".lock").path, O_CREAT | O_RDWR, S_IRUSR | S_IWUSR)
    guard fd >= 0 else { throw POSIXError(.EIO) }
    defer { Darwin.close(fd) }
    guard flock(fd, LOCK_EX) == 0 else { throw POSIXError(.EIO) }
    defer { flock(fd, LOCK_UN) }
    return try operation()
  }

  private func read<T: Decodable>(_ name: String, as: T.Type) throws -> T? {
    let path = root.appendingPathComponent(name)
    guard FileManager.default.fileExists(atPath: path.path) else { return nil }
    return try JSONDecoder().decode(T.self, from: Data(contentsOf: path))
  }

  private func write<T: Encodable>(_ name: String, _ value: T) throws {
    let path = root.appendingPathComponent(name)
    try PacketCapture.bytes(value).write(to: path, options: [.atomic, .completeFileProtectionUntilFirstUserAuthentication])
    guard chmod(path.path, S_IRUSR | S_IWUSR) == 0 else { throw POSIXError(.EIO) }
  }

  func installation() throws -> PacketInstallationIdentity {
    try locked {
      if let value = try read("installation.json", as: PacketInstallationIdentity.self) { return value }
      let value = PacketInstallationIdentity(configurationId: UUID().uuidString.lowercased(),
        ownerEpoch: UUID().uuidString.lowercased())
      try write("installation.json", value)
      return value
    }
  }

  // A process launch starts empty. Remove the current record and obsolete
  // journal artifacts from older builds; the installation identity remains.
  // capture.json is the one current record shared with a possibly live
  // PacketTunnel process, so it is never deleted without that process stopping.
  func reset() throws {
    try locked {
      let files = try FileManager.default.contentsOfDirectory(at: root, includingPropertiesForKeys: nil)
      for file in files {
        let name = file.lastPathComponent
        if name == "handoff.json" || name == "active-owner.json" ||
            name == "configuration-lease-owner.json" || name.hasPrefix("lease-") ||
            name.hasPrefix("capture-") || name.hasPrefix("foreground-") ||
            name.hasPrefix("routing-") || name.hasPrefix("observation-") {
          try FileManager.default.removeItem(at: file)
        }
      }
    }
  }

  func current() throws -> Record? {
    try locked { try read("capture.json", as: Record.self) }
  }

  func save(_ value: Record) throws {
    try locked { try write("capture.json", value) }
  }

  @discardableResult
  func update<T>(owner: NativeNetworkCaptureOwner, planHash: String,
                 _ mutation: (inout Record) throws -> T) throws -> T {
    try locked {
      guard var value = try read("capture.json", as: Record.self) else {
        throw ViloxError.invalid("IOS_PACKET_OWNER_UNKNOWN")
      }
      guard try PacketCapture.same(value.owner, owner), value.planHash == planHash else {
        throw ViloxError.invalid("IOS_PACKET_OWNER_PLAN_CHANGED")
      }
      let result = try mutation(&value)
      try write("capture.json", value)
      return result
    }
  }

  func prepare(_ request: NativeNetworkCapturePrepareRequest, controlBootstrapSHA256: String) throws -> Record {
    guard let plan = request.iosPacketTunnelPlan, let token = request.carrierToken,
          token.count == 64, token.allSatisfy({ $0.isHexDigit && !$0.isUppercase }),
          PacketCapture.sha256(Data(token.utf8)) == plan.carrierTokenSHA256,
          try PacketCapture.authorizationPolicyHash(plan) == plan.authorizationPolicyHash else {
      throw ViloxError.invalid("IOS_PACKET_TOKEN_PLAN_INVALID")
    }
    let identity = try installation()
    guard plan.sourceIdentity.configurationId == identity.configurationId,
          plan.sourceIdentity.ownerEpoch == identity.ownerEpoch,
          plan.sourceIdentity.appGroupId == PacketCapture.group,
          plan.configurationLeaseId == request.owner.networkSessionId else {
      throw ViloxError.invalid("IOS_PACKET_INSTALLATION_CHANGED")
    }
    let hash = try PacketCapture.planHash(owner: request.owner, plan: plan)
    return try locked {
      var value = Record(controlBootstrapSHA256: controlBootstrapSHA256, owner: request.owner,
        plan: plan, planHash: hash, token: token, state: "prepared", permission: "unknown",
        providerRunId: nil, packetPumpState: "not-started", carrierState: "not-connected",
        systemVPNStatus: "unknown", osStatusObservedAt: nil, observedAt: PacketCapture.now(),
        configurationHash: nil, configurationPresence: "unknown", configurationObservedAt: nil,
        consentRequestId: nil, consentState: "not_requested", stopRequestId: nil,
        stopReason: nil, error: nil, events: [])
      value.event("prepared", detail: request.requestId)
      try write("capture.json", value)
      return value
    }
  }
}

struct PacketCaptureEvent: Codable {
  let sequence: Int
  let at: String
  let kind: String
  let detail: String?
}
