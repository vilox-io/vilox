import Foundation
import Darwin

// All three executables use a single App Group lock and atomic files. No HTTP
// service or background App process owns the extension's data-plane lifetime.
final class CaptureJournal {
  private struct CaptureLifecycle: Decodable {
    let owner: NativeNetworkCaptureOwner
    let state: String
    let packetPumpState: String
    let carrierState: String
    let events: [PacketCaptureEvent]

    var closed: Bool { state == "closed" && packetPumpState == "retired" && carrierState == "closed" }
  }

  private struct LeaseLifecycle: Decodable {
    let leaseId: String
    let state: String
    let activeCaptureKey: String?

    var closed: Bool { state == "restored" && activeCaptureKey == nil }
  }

  let root: URL
  private let processLock = NSLock()
  init() throws {
    guard let container = FileManager.default.containerURL(forSecurityApplicationGroupIdentifier: PacketCapture.group) else {
      throw ViloxError.invalid("IOS_PACKET_APP_GROUP_UNAVAILABLE")
    }
    // CoreDevice's paired file service exposes the App Group's Library tree.
    // Keep the shared journal in Application Support so the Mac can observe
    // the extension without activating the Agent or disturbing the tested App.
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
    if let capture = value as? PacketCaptureRecord {
      // A complete immutable projection is read through the paired App Group
      // file service. Status/event polling never activates the Agent App.
      var operations: [String: Any] = [:]
      for (id, operation) in capture.operations {
        operations[id] = ["requestId": id, "kind": operation.kind,
          "state": ["completed", "failed"].contains(operation.stage) ? operation.stage : "running"]
      }
      let events: [[String: Any]] = try capture.events.map { event in
        let bytes = try PacketCapture.bytes(event)
        return ["sequence": String(event.sequence), "eventJson": String(decoding: bytes, as: UTF8.self), "sha256": PacketCapture.sha256(bytes)]
      }
      var snapshot: [String: Any] = ["version": "1", "controlBootstrapSHA256": capture.controlBootstrapSHA256,
        "owner": try jsonObject(PacketCapture.bytes(capture.owner)), "sourceIdentity": try jsonObject(PacketCapture.bytes(capture.plan.sourceIdentity)),
        "planHash": capture.planHash, "result": try capture.result(journalOnly: true), "sourceResult": try capture.result(),
        "operations": operations, "events": events]
      if let fence = capture.sourceFence, let operation = capture.operations[fence.requestId], let frontier = capture.sourceFrontierJson {
        snapshot["fence"] = ["protocolVersion": "2.0.0", "owner": try jsonObject(PacketCapture.bytes(fence.owner)),
          "planHash": fence.planHash, "controllerPreparationId": fence.controllerPreparationId,
          "sourceIdentity": try jsonObject(PacketCapture.bytes(fence.sourceIdentity)),
          "operation": ["requestId": fence.requestId, "kind": "source_fence", "state": ["completed", "failed"].contains(operation.stage) ? operation.stage : "running"],
          "frontierJson": frontier, "frontierSHA256": PacketCapture.sha256(Data(frontier.utf8)),
          "eventHighWatermark": String(capture.events.count), "systemConsent": (try capture.result())["systemConsent"]!]
      }
      try write("observation-" + PacketCapture.ownerKey(capture.owner) + ".json", try JSONDecoder().decode(JSONValue.self, from: jsonBytes(snapshot)))
    }
  }
  private func recordName(_ key: String) throws -> String {
    guard key.count == 64, key.allSatisfy({ $0.isHexDigit && !$0.isUppercase }) else {
      throw ViloxError.invalid("IOS_PACKET_OWNER_KEY_INVALID")
    }
    return "capture-" + key + ".json"
  }
  func foregroundRecord(_ id: String) throws -> PacketForegroundRecord? {
    try locked { try read("foreground-" + PacketCapture.sha256(Data(id.utf8)) + ".json", as: PacketForegroundRecord.self) }
  }
  func foregroundFacts(_ id: String) throws -> [String: Any]? {
    guard let value = try foregroundRecord(id) else { return nil }
    var facts: [String: Any] = ["requestId": id, "returnState": value.stage == "restored" ? "restored" : "unknown", "observedAt": value.observedAt]
    if let restoreBundleId = value.restoreBundleId { facts["restoreBundleId"] = restoreBundleId }
    if let field = value.activationDispatched { facts["activationDispatched"] = field }
    if let field = value.activationConfirmed { facts["activationConfirmed"] = field }
    if let field = value.restoreDispatched { facts["restoreDispatched"] = field }
    if let field = value.restoreConfirmed { facts["restoreConfirmed"] = field }
    if let field = value.controlQuiescent { facts["controlQuiescent"] = field }
    return facts
  }
  func saveForeground(_ value: PacketForegroundRecord) throws {
    try locked { try write("foreground-" + PacketCapture.sha256(Data(value.handoff.id.utf8)) + ".json", value) }
  }
  // Only the original Runner finalizer calls this after its task, queue and
  // watcher have stopped producing foreground effects. Effect replies remain
  // unchanged, including an unknown return to the original App.
  func finishForegroundControl(_ handoff: PacketCaptureHandoff) throws {
    try locked {
      let name = "foreground-" + PacketCapture.sha256(Data(handoff.id.utf8)) + ".json"
      guard var value = try read(name, as: PacketForegroundRecord.self), try PacketCapture.same(value.handoff, handoff) else {
        throw ViloxError.invalid("IOS_PACKET_FOREGROUND_FINALIZER_OWNER_CHANGED")
      }
      if let pending = try read("handoff.json", as: PacketCaptureHandoff.self), pending.id == handoff.id {
        guard try PacketCapture.same(pending, handoff) else { throw ViloxError.invalid("IOS_PACKET_FOREGROUND_FINALIZER_OWNER_CHANGED") }
        try FileManager.default.removeItem(at: root.appendingPathComponent("handoff.json"))
      }
      value.controlQuiescent = true; value.observedAt = PacketCapture.now()
      try write(name, value)
    }
  }
  // Exact current journal census: absence of active-owner alone cannot hide
  // a saved configuration lease or an independently pending foreground task.
  func controlClosureFrontier() throws -> [[String: String]] {
    try locked {
      var frontier: [[String: String]] = []
      for file in try FileManager.default.contentsOfDirectory(at: root, includingPropertiesForKeys: nil).sorted(by: { $0.lastPathComponent < $1.lastPathComponent }) {
        let name = file.lastPathComponent
        if name.hasPrefix("lease-") && name.hasSuffix(".json") {
          guard let lease = try read(name, as: LeaseLifecycle.self), lease.closed else { throw ViloxError.invalid("IOS_AGENT_CONTROL_CONFIGURATION_STILL_OWNED") }
          frontier.append(["kind": "configuration", "id": lease.leaseId, "state": lease.state, "sha256": PacketCapture.sha256(try Data(contentsOf: file))])
        } else if name.hasPrefix("capture-") && name.hasSuffix(".json") {
          guard let capture = try read(name, as: CaptureLifecycle.self), capture.closed else { throw ViloxError.invalid("IOS_AGENT_CONTROL_SOURCE_STILL_OWNED") }
          frontier.append(["kind": "capture", "id": capture.owner.captureId, "state": capture.state, "eventHighWatermark": String(capture.events.count), "sha256": PacketCapture.sha256(try Data(contentsOf: file))])
        }
      }
      guard try read("handoff.json", as: PacketCaptureHandoff.self) == nil else { throw ViloxError.invalid("IOS_AGENT_CONTROL_FOREGROUND_STILL_OWNED") }
      return frontier
    }
  }
  func activeRecord() throws -> (String, PacketCaptureRecord)? {
    try locked {
      guard let key = try read("active-owner.json", as: String.self) else { return nil }
      let name = try recordName(key)
      guard let lifecycle = try read(name, as: CaptureLifecycle.self), !lifecycle.closed,
            let value = try read(name, as: PacketCaptureRecord.self) else { return nil }
      return (key, value)
    }
  }
  private func checkSource(_ value: PacketCaptureRecord, owner: NativeNetworkCaptureOwner,
                           planHash: String, identity: IOSPacketTunnelSourceIdentity,
                           allowFencedUpgrade: Bool = false) throws {
    guard try PacketCapture.same(value.owner, owner), value.planHash == planHash,
          try PacketCapture.same(value.plan.sourceIdentity, identity),
          identity.appGroupId == PacketCapture.group else {
      throw ViloxError.invalid("IOS_PACKET_SOURCE_IDENTITY_CHANGED")
    }
    if allowFencedUpgrade && value.generationFenced && value.sourceFence != nil { return }
    guard let installation = try read("installation.json", as: PacketInstallationIdentity.self),
          installation.configurationId == identity.configurationId,
          installation.ownerEpoch == identity.ownerEpoch else {
      throw ViloxError.invalid("IOS_PACKET_SOURCE_IDENTITY_CHANGED")
    }
  }
  func sourceRecord(owner: NativeNetworkCaptureOwner, planHash: String,
                    identity: IOSPacketTunnelSourceIdentity) throws -> PacketCaptureRecord {
    try locked {
      guard let value = try read(try recordName(PacketCapture.ownerKey(owner)), as: PacketCaptureRecord.self) else {
        throw ViloxError.invalid("IOS_PACKET_SOURCE_UNKNOWN")
      }
      try checkSource(value, owner: owner, planHash: planHash, identity: identity, allowFencedUpgrade: true)
      return value
    }
  }
  func admitFence(_ request: NativeIOSPacketSourceFenceRequest) throws -> Bool {
    let key = try PacketCapture.ownerKey(request.owner)
    return try update(key) { value in
      try checkSource(value, owner: request.owner, planHash: request.planHash, identity: request.sourceIdentity, allowFencedUpgrade: true)
      if let original = value.sourceFence {
        guard try PacketCapture.same(original, request) else { throw ViloxError.invalid("IOS_PACKET_SOURCE_FENCE_CHANGED") }
        return false
      }
      // Freeze the entire original inventory before appending this independent
      // operation. A Host-only Stop remains in the request, not a fake native row.
      let operations = value.operations.values.sorted { $0.requestId < $1.requestId }.map { operation in
        ["requestId": operation.requestId, "kind": operation.kind, "state": operation.stage, "fingerprint": operation.fingerprint]
      }
      var frontier: [String: Any] = ["owner": try jsonObject(PacketCapture.bytes(value.owner)),
        "planHash": value.planHash, "sourceIdentity": try jsonObject(PacketCapture.bytes(value.plan.sourceIdentity)),
        "fenceRequestId": request.requestId, "eventHighWatermark": String(value.events.count),
        "generationFenced": true, "operations": operations]
      if let id = request.hostStopRequestId { frontier["hostStopRequestId"] = id }
      guard value.operations[request.requestId] == nil else { throw ViloxError.invalid("IOS_PACKET_REQUEST_ID_REUSE") }
      let alreadyClosed = value.state == "closed"
      value.generationFenced = true; value.sourceFence = request
      value.sourceFrontierJson = String(decoding: try jsonBytes(frontier), as: UTF8.self)
      // Existing operation outcomes are immutable. The generation fence revokes
      // future consent/start/Stop admission, not the original journal history.
      value.operations[request.requestId] = PacketCaptureOperation(requestId: request.requestId, kind: "source_fence",
        fingerprint: PacketCapture.sha256(try PacketCapture.bytes(request)), stage: alreadyClosed ? "completed" : "admitted")
      if !alreadyClosed { value.event("source_generation_fenced") }
      return !alreadyClosed
    }
  }
  func fenceResult(_ key: String) throws -> [String: Any] {
    let value = try record(key)
    guard let request = value.sourceFence, let operation = value.operations[request.requestId],
          let frontier = value.sourceFrontierJson else { throw ViloxError.invalid("IOS_PACKET_SOURCE_FENCE_UNKNOWN") }
    var result: [String: Any] = ["protocolVersion": "2.0.0", "owner": try jsonObject(PacketCapture.bytes(request.owner)),
      "planHash": request.planHash, "controllerPreparationId": request.controllerPreparationId,
      "sourceIdentity": try jsonObject(PacketCapture.bytes(request.sourceIdentity)),
      "operation": ["requestId": request.requestId, "kind": "source_fence", "state": ["completed", "failed"].contains(operation.stage) ? operation.stage : "running"],
      "frontierJson": frontier, "frontierSHA256": PacketCapture.sha256(Data(frontier.utf8)),
      "eventHighWatermark": String(value.events.count), "systemConsent": (try value.result())["systemConsent"]!]
    if let facts = try foregroundFacts(request.requestId) { result["iosForegroundHandoff"] = facts }
    return result
  }
  func retireSource(_ request: NativeIOSPacketSourceRetirementRequest) throws -> PacketCaptureRecord {
    let key = try PacketCapture.ownerKey(request.owner)
    return try update(key) { value in
      try checkSource(value, owner: request.owner, planHash: request.planHash, identity: request.sourceIdentity)
      guard let fence = value.sourceFence,
            let frontier = value.sourceFrontierJson,
            request.proof.frontierSHA256 == PacketCapture.sha256(Data(frontier.utf8)),
            request.proof.fenceRequestId == fence.requestId, request.proof.requestId == request.requestId,
            request.proof.originalPreparationId == value.owner.preparationId,
            request.proof.controlKind == "ios_agent_control", request.proof.originalControlBootstrapSHA256 == value.controlBootstrapSHA256,
            request.proof.controllerPreparationId == request.controllerPreparationId,
            request.proof.sourceResourceId == value.owner.captureId + ":vpn",
            request.proof.providerRunId == value.providerRunId,
            value.operations[fence.requestId]?.stage == "completed",
            value.generationFenced, value.packetPumpState == "retired", value.carrierState == "closed", !value.configurationRestored,
            (value.systemVPNStatus == "disconnected" && value.configurationPresence == "present") ||
              (value.systemVPNStatus == "invalid" && value.configurationPresence == "absent") else {
        throw ViloxError.invalid("IOS_PACKET_SOURCE_RETIREMENT_UNRESOLVED")
      }
      let fingerprint = PacketCapture.sha256(try PacketCapture.bytes(request))
      if let previous = value.operations[request.requestId] {
        guard previous.fingerprint == fingerprint else { throw ViloxError.invalid("IOS_PACKET_REQUEST_ID_REUSE") }
        return value
      }
      value.sourceTermination = request.proof; value.state = "closed"
      value.operations[request.requestId] = PacketCaptureOperation(requestId: request.requestId, kind: "source_retirement", fingerprint: fingerprint, stage: "completed")
      value.event("source_retirement_observed")
      return value
    }
  }
  private func leaseName(_ leaseId: String) -> String { "lease-" + PacketCapture.sha256(Data(leaseId.utf8)) + ".json" }
  func lease(_ leaseId: String) throws -> PacketConfigurationLease? {
    try locked { try read(leaseName(leaseId), as: PacketConfigurationLease.self) }
  }
  func createLease(_ value: PacketConfigurationLease) throws -> PacketConfigurationLease {
    try locked {
      if let previous = try read(leaseName(value.leaseId), as: PacketConfigurationLease.self) {
        guard previous.state != "restored" else { throw ViloxError.invalid("IOS_PACKET_CONFIGURATION_LEASE_ALREADY_RESTORED") }
        guard try PacketCapture.same(previous.sourceIdentity, value.sourceIdentity), previous.baselineHash == value.baselineHash,
              previous.authorizationPolicyHash == value.authorizationPolicyHash else { throw ViloxError.invalid("IOS_PACKET_LEASE_POLICY_CHANGED") }
        return previous
      }
      if let active = try read("configuration-lease-owner.json", as: String.self), active != value.leaseId,
         let previous = try read(leaseName(active), as: LeaseLifecycle.self), !previous.closed {
        throw ViloxError.invalid("IOS_PACKET_OTHER_CONFIGURATION_LEASE_HELD")
      }
      try write(leaseName(value.leaseId), value)
      try write("configuration-lease-owner.json", value.leaseId)
      return value
    }
  }
  @discardableResult
  func updateLease<T>(_ leaseId: String, _ mutation: (inout PacketConfigurationLease) throws -> T) throws -> T {
    try locked {
      guard var value = try read(leaseName(leaseId), as: PacketConfigurationLease.self) else { throw ViloxError.invalid("IOS_PACKET_CONFIGURATION_LEASE_UNKNOWN") }
      let result = try mutation(&value)
      try write(leaseName(leaseId), value)
      return result
    }
  }
  func admitConfigurationRestore(_ request: NativeIOSConfigurationRestoreRequest) throws -> Bool {
    if try lease(request.leaseId) == nil {
      guard !request.queryOnly else { return false }
      let installation = try self.installation()
      guard request.sourceIdentity.configurationId == installation.configurationId,
            request.sourceIdentity.ownerEpoch == installation.ownerEpoch,
            request.sourceIdentity.appGroupId == PacketCapture.group else { throw ViloxError.invalid("IOS_PACKET_CONFIGURATION_LEASE_IDENTITY_CHANGED") }
      let original = PacketConfigurationLease(leaseId: request.leaseId, networkSessionId: request.networkSessionId,
        sourceIdentity: request.sourceIdentity, baselineHash: request.baselineHash, authorizationPolicyHash: nil,
        state: "not-acquired", operations: [:])
      _ = try createLease(original)
    }
    return try updateLease(request.leaseId) { lease in
      guard lease.networkSessionId == request.networkSessionId, lease.baselineHash == request.baselineHash,
            try PacketCapture.same(lease.sourceIdentity, request.sourceIdentity) else { throw ViloxError.invalid("IOS_PACKET_CONFIGURATION_LEASE_CHANGED") }
      if let original = lease.restoreRequest {
        var original = original; original.queryOnly = request.queryOnly
        original.controllerPreparationId = request.controllerPreparationId
        guard try PacketCapture.same(original, request) else { throw ViloxError.invalid("IOS_PACKET_CONFIGURATION_RESTORE_REQUEST_REUSE") }
        return false
      }
      guard request.queryOnly == false else { return false }
      guard lease.activeCaptureKey == nil, lease.state != "restored", lease.state != "restoring" else {
        throw ViloxError.invalid("IOS_PACKET_CONFIGURATION_LEASE_RUNTIME_ACTIVE")
      }
      lease.restoreRequest = request
      lease.operations[request.requestId] = PacketCaptureOperation(requestId: request.requestId, kind: "configuration-restore",
        fingerprint: PacketCapture.sha256(try PacketCapture.bytes(request)), stage: "admitted")
      return true
    }
  }
  func configurationRestoreResult(_ request: NativeIOSConfigurationRestoreRequest, forSettlement: Bool = false) throws -> [String: Any] {
    guard let lease = try lease(request.leaseId) else {
      return ["protocolVersion": "2.0.0", "deviceId": request.deviceId, "preparationId": request.preparationId,
        "requestId": request.requestId, "networkSessionId": request.networkSessionId, "leaseId": request.leaseId,
        "sourceIdentity": try jsonObject(PacketCapture.bytes(request.sourceIdentity)), "baselineHash": request.baselineHash,
        "operation": ["requestId": request.requestId, "kind": "configuration-restore", "state": "unknown"],
        "configurationRestored": false, "systemVPNStatus": "unknown", "configurationPresence": "unknown"]
    }
    if let original = lease.restoreRequest {
      var comparable = original; comparable.queryOnly = request.queryOnly
      comparable.controllerPreparationId = request.controllerPreparationId
      guard try PacketCapture.same(comparable, request) else { throw ViloxError.invalid("IOS_PACKET_CONFIGURATION_RESTORE_REQUEST_REUSE") }
    }
    if let result = lease.restoreResult {
      let object = try jsonObject(PacketCapture.bytes(result))
      if forSettlement || object["iosForegroundHandoff"] != nil { return object }
    }
    let operation = lease.operations[request.requestId]
    return ["protocolVersion": "2.0.0", "deviceId": request.deviceId, "preparationId": request.preparationId,
      "requestId": request.requestId, "networkSessionId": request.networkSessionId, "leaseId": request.leaseId,
      "sourceIdentity": try jsonObject(PacketCapture.bytes(request.sourceIdentity)), "baselineHash": request.baselineHash,
      "operation": ["requestId": request.requestId, "kind": "configuration-restore", "state": operation == nil ? "unknown" : operation?.stage == "failed" ? "failed" : "running"],
      "configurationLease": lease.facts(), "configurationRestored": false, "systemVPNStatus": "unknown", "configurationPresence": "unknown"]
  }
  func installation() throws -> PacketInstallationIdentity {
    try locked {
      if let value = try read("installation.json", as: PacketInstallationIdentity.self) { return value }
      let value = PacketInstallationIdentity(configurationId: UUID().uuidString.lowercased(), ownerEpoch: UUID().uuidString.lowercased())
      try write("installation.json", value)
      return value
    }
  }
  func record(_ key: String) throws -> PacketCaptureRecord {
    try locked {
      guard let value = try read(try recordName(key), as: PacketCaptureRecord.self) else { throw ViloxError.invalid("IOS_PACKET_OWNER_UNKNOWN") }
      return value
    }
  }
  @discardableResult
  func update<T>(_ key: String, _ mutation: (inout PacketCaptureRecord) throws -> T) throws -> T {
    try locked {
      let name = try recordName(key)
      guard var value = try read(name, as: PacketCaptureRecord.self) else { throw ViloxError.invalid("IOS_PACKET_OWNER_UNKNOWN") }
      let result = try mutation(&value)
      try write(name, value)
      return result
    }
  }
  func prepare(_ request: NativeNetworkCapturePrepareRequest, controlBootstrapSHA256: String) throws -> PacketCaptureRecord {
    guard let plan = request.iosPacketTunnelPlan, let token = request.carrierToken,
          token.count == 64, token.allSatisfy({ $0.isHexDigit && !$0.isUppercase }),
          PacketCapture.sha256(Data(token.utf8)) == plan.carrierTokenSHA256,
          try PacketCapture.authorizationPolicyHash(plan) == plan.authorizationPolicyHash else {
      throw ViloxError.invalid("IOS_PACKET_TOKEN_PLAN_INVALID")
    }
    let identity = try installation()
    guard plan.sourceIdentity.configurationId == identity.configurationId,
          plan.sourceIdentity.ownerEpoch == identity.ownerEpoch,
          plan.sourceIdentity.appGroupId == PacketCapture.group, plan.configurationLeaseId == request.owner.networkSessionId else { throw ViloxError.invalid("IOS_PACKET_INSTALLATION_CHANGED") }
    let key = try PacketCapture.ownerKey(request.owner)
    let fingerprint = PacketCapture.sha256(try PacketCapture.bytes(request))
    return try locked {
      let name = try recordName(key)
      if let previous = try read(name, as: PacketCaptureRecord.self) {
        guard let operation = previous.operations[request.requestId], operation.fingerprint == fingerprint else {
          throw ViloxError.invalid("IOS_PACKET_OWNER_OR_REQUEST_REUSE")
        }
        return previous // A lost response queries this exact operation; never replay.
      }
      if let active = try read("active-owner.json", as: String.self), active != key,
         let existing = try read(try recordName(active), as: CaptureLifecycle.self), !existing.closed {
        throw ViloxError.invalid("IOS_PACKET_OTHER_OWNER_ACTIVE")
      }
      let hash = try PacketCapture.planHash(owner: request.owner, plan: plan)
      var value = PacketCaptureRecord(controlBootstrapSHA256: controlBootstrapSHA256, owner: request.owner, plan: plan, planHash: hash, token: token,
        state: "prepared", permission: "unknown", operations: [:], events: [], packetPumpState: "not-started",
        carrierState: "not-connected", systemVPNStatus: "unknown", journalObservedAt: PacketCapture.now(), configurationRestored: false)
      if let lease = try read(leaseName(plan.configurationLeaseId), as: PacketConfigurationLease.self), lease.state != "restored" {
        value.configurationLeaseSnapshot = try JSONDecoder().decode(JSONValue.self, from: jsonBytes(lease.facts()))
      }
      value.operations[request.requestId] = PacketCaptureOperation(requestId: request.requestId, kind: "prepare", fingerprint: fingerprint, stage: "completed")
      value.event("prepared")
      try write(name, value)
      try write("active-owner.json", key)
      return value
    }
  }
  func admit<T: Encodable>(_ key: String, owner: NativeNetworkCaptureOwner, requestId: String,
                            planHash: String, kind: String, request: T,
                            authorization: IOSConnectionAuthorization? = nil) throws -> Bool {
    let fingerprint = PacketCapture.sha256(try PacketCapture.bytes(request))
    return try update(key) { value in
      guard try PacketCapture.same(value.owner, owner), value.planHash == planHash else {
        throw ViloxError.invalid("IOS_PACKET_OWNER_PLAN_CHANGED")
      }
      if let original = value.operations[requestId] {
        guard original.fingerprint == fingerprint, original.kind == kind else { throw ViloxError.invalid("IOS_PACKET_REQUEST_ID_REUSE") }
        return false
      }
      guard !value.operations.values.contains(where: { !["completed", "failed"].contains($0.stage) }) else {
        throw ViloxError.invalid("IOS_PACKET_OPERATION_UNSETTLED")
      }
      if value.generationFenced {
        throw ViloxError.invalid("IOS_PACKET_GENERATION_FENCED")
      }
      if kind == "consent" {
        guard let authorization, authorization.policyHash == value.plan.authorizationPolicyHash,
              try PacketCapture.authorizationPolicyHash(value.plan) == authorization.policyHash,
              value.state == "prepared" || value.state == "consent_required" else {
          throw ViloxError.invalid("IOS_PACKET_CONNECTION_AUTHORIZATION_REQUIRED")
        }
      } else if kind == "start" {
        guard value.permission == "granted", value.state == "prepared" else { throw ViloxError.invalid("IOS_PACKET_CONSENT_REQUIRED") }
      } else if kind == "stop", value.state == "closed" {
        value.operations[requestId] = PacketCaptureOperation(requestId: requestId, kind: kind, fingerprint: fingerprint, stage: "completed")
        return false
      }
      value.operations[requestId] = PacketCaptureOperation(requestId: requestId, kind: kind, fingerprint: fingerprint, stage: "admitted", authorization: authorization)
      value.event("operation_admitted", detail: kind)
      return true
    }
  }
  func enqueue(_ handoff: PacketCaptureHandoff) throws {
    try locked {
      if let current = try read("handoff.json", as: PacketCaptureHandoff.self), current.id != handoff.id {
        guard handoff.kind == "source_fence", handoff.captureKey == current.captureKey else {
          throw ViloxError.invalid("IOS_PACKET_FOREGROUND_HANDOFF_BUSY")
        }
      }
      try write("handoff.json", handoff)
    }
  }
  func signalForegroundCommand() {
    CFNotificationCenterPostNotification(CFNotificationCenterGetDarwinNotifyCenter(), CFNotificationName(PacketCapture.notification), nil, nil, true)
  }
  func pending() throws -> PacketCaptureHandoff? { try locked { try read("handoff.json", as: PacketCaptureHandoff.self) } }
  func claim(_ handoff: PacketCaptureHandoff) throws -> Bool {
    // A durable command alone is not an input grant. Runner first owns its
    // XCTest slot and confirms foreground activation; only then signal/claim.
    if handoff.kind == "routing" {
      return try locked {
        let name = "foreground-" + PacketCapture.sha256(Data(handoff.id.utf8)) + ".json"
        guard let pending = try read("handoff.json", as: PacketCaptureHandoff.self), try PacketCapture.same(pending, handoff),
              var foreground = try read(name, as: PacketForegroundRecord.self), try PacketCapture.same(foreground.handoff, handoff),
              foreground.controlQuiescent != true, foreground.activationConfirmed == true, foreground.stage == "activated" else { return false }
        foreground.stage = "observing"
        try write(name, foreground)
        return true
      }
    }
    guard let foreground = try foregroundRecord(handoff.id), foreground.activationConfirmed == true,
          foreground.controlQuiescent != true, foreground.stage == "activated" else { return false }
    if let request = handoff.configurationRestoreRequest {
      return try updateLease(request.leaseId) { lease in
        guard lease.operations[request.requestId]?.stage == "admitted" else { return false }
        lease.operations[request.requestId]?.stage = "applying"; lease.state = "restoring"
        return true
      }
    }
    guard let key = handoff.captureKey, let request = handoff.requestId else { return true }
    return try update(key) { value in
      guard var operation = value.operations[request], operation.kind == handoff.kind else { throw ViloxError.invalid("IOS_PACKET_OPERATION_UNKNOWN") }
      guard operation.stage == "admitted" else { return false }
      operation.stage = "applying"
      value.operations[request] = operation
      value.event("foreground_handoff_claimed", detail: operation.kind)
      return true
    }
  }
  func complete(_ handoff: PacketCaptureHandoff) throws {
    try locked {
      if let current = try read("handoff.json", as: PacketCaptureHandoff.self), current.id == handoff.id {
        try FileManager.default.removeItem(at: root.appendingPathComponent("handoff.json"))
      }
    }
  }
  func routingResult(_ id: String, value: [String: Any]? = nil) throws -> [String: Any]? {
    let name = "routing-" + PacketCapture.sha256(Data(id.utf8)) + ".json"
    return try locked {
      if let value {
        try write(name, try JSONDecoder().decode(JSONValue.self, from: jsonBytes(value)))
        return value
      }
      guard let bytes = try read(name, as: JSONValue.self) else { return nil }
      return try jsonObject(PacketCapture.bytes(bytes))
    }
  }
}

final class CaptureSignal {
  private let callback: () -> Void
  init(_ callback: @escaping () -> Void) {
    self.callback = callback
    CFNotificationCenterAddObserver(CFNotificationCenterGetDarwinNotifyCenter(), Unmanaged.passUnretained(self).toOpaque(), { _, observer, _, _, _ in
      guard let observer else { return }
      let signal = Unmanaged<CaptureSignal>.fromOpaque(observer).takeUnretainedValue()
      DispatchQueue.main.async { signal.callback() }
    }, PacketCapture.notification, nil, .deliverImmediately)
  }
  deinit { CFNotificationCenterRemoveEveryObserver(CFNotificationCenterGetDarwinNotifyCenter(), Unmanaged.passUnretained(self).toOpaque()) }
}
