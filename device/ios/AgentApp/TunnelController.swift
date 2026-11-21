import Foundation
import NetworkExtension
import SwiftUI

@MainActor
final class TunnelController: ObservableObject {
  @Published var summary = "Ready for the paired computer"
  @Published var engine = "Not configured"
  @Published var vpnStatus = "Unknown"
  @Published var canStop = false
  private var signal: CaptureSignal?
  private var busy = false
  private var foregroundGrant: String?
  func admitForeground(_ handoff: PacketCaptureHandoff) throws {
    guard foregroundGrant == nil || foregroundGrant == handoff.id else { throw ViloxError.invalid("IOS_PACKET_FOREGROUND_HANDOFF_BUSY") }
    foregroundGrant = handoff.id
    becameActive()
  }
  private var statusObserver: NSObjectProtocol?
  private var selectedManager: NETunnelProviderManager?
  private var selectedKey: String?
  private lazy var controlMailbox = AgentControlMailbox(controller: self)
  func openControlURL(_ url: URL) { controlMailbox.open(url) }
  func controlFailure(_ error: Error) { summary = "Agent control needs attention: " + String(describing: error) }

  init() {
    do { _ = try AgentControlMailbox.directory() } catch { summary = "Agent control storage unavailable" }
    signal = CaptureSignal { [weak self] in self?.becameActive() }
    statusObserver = NotificationCenter.default.addObserver(forName: .NEVPNStatusDidChange, object: nil, queue: .main) { [weak self] _ in
      Task { @MainActor in self?.updateDisplay() }
    }
  }
  deinit { if let statusObserver { NotificationCenter.default.removeObserver(statusObserver) } }
  func becameActive() {
    controlMailbox.becameActive()
    guard UIApplication.shared.applicationState == .active, !busy else { return }
    Task {
      guard !busy else { return }
      do {
        let journal = try CaptureJournal()
        guard let handoff = try journal.pending(), handoff.id == foregroundGrant else {
          if let (key, record) = try journal.activeRecord() {
            selectedKey = key; engine = record.plan.engineIdentity
            selectedManager = try await manager(record.plan.sourceIdentity.configurationId)
          } else {
            selectedKey = nil; engine = "Not configured"
            selectedManager = try await manager(journal.installation().configurationId)
          }
          updateDisplay(); return
        }
        guard try journal.claim(handoff) else { return } // applying/unknown is query-only, including after App restart.
        busy = true
        defer { busy = false; foregroundGrant = nil; DispatchQueue.main.async { self.becameActive() } }
        do {
          if handoff.kind == "routing" { try await route(handoff, journal: journal) }
          else if let request = handoff.configurationRestoreRequest { try await restoreSession(request, journal: journal) }
          else if let key = handoff.captureKey, let requestId = handoff.requestId {
            selectedKey = key
            let record = try journal.record(key)
            engine = record.plan.engineIdentity
            try PacketCapture.validateDelivery(record.plan.sourceIdentity.delivery, agent: .main)
            switch handoff.kind {
            case "consent": try await consent(key, requestId: requestId, journal: journal)
            case "start": try await start(key, requestId: requestId, journal: journal)
            case "stop": try await stop(key, requestId: requestId, journal: journal)
            case "source_fence":
              if record.state == "closed" { try journal.update(key) { $0.operations[requestId]?.stage = "completed" } }
              else { try await stop(key, requestId: requestId, journal: journal) }
            default: throw ViloxError.invalid("IOS_PACKET_OPERATION_UNSUPPORTED")
            }
          }
          if let key = handoff.captureKey, let requestId = handoff.requestId {
            try journal.update(key) { $0.operations[requestId]?.foregroundSettled = true }
          }
          try journal.complete(handoff)
        } catch {
          if let key = handoff.captureKey, let requestId = handoff.requestId {
            try journal.update(key) { value in
              value.operations[requestId]?.stage = "failed"
              value.operations[requestId]?.foregroundSettled = true
              value.operations[requestId]?.error = "IOS_PACKET_FOREGROUND_OPERATION_FAILED"
              value.error = "IOS_PACKET_FOREGROUND_OPERATION_FAILED"
              // A failed stop or lost status leaves actual lifecycle facts intact.
              value.state = "unresolved"
              // A save/load/start error is not proof the user denied VPN
              // authorization. Preserve pending consent unless success was observed.
              value.event("foreground_operation_failed", detail: "\(handoff.kind): \(error)")
            }
          } else if let request = handoff.configurationRestoreRequest {
            try journal.updateLease(request.leaseId) { lease in
              lease.operations[request.requestId]?.stage = "failed"
              lease.operations[request.requestId]?.error = "IOS_PACKET_CONFIGURATION_RESTORE_UNRESOLVED"
              lease.state = "unknown"
            }
          } else if let request = handoff.routingRequest {
            _ = try journal.routingResult(handoff.id, value: unavailable(request, reason: "IOS_PACKET_PREFLIGHT_FAILED"))
          }
          try journal.complete(handoff)
          summary = "The computer must reconcile the original operation"
        }
        updateDisplay()
      } catch { summary = "Agent capability unavailable: App Group or request is not accessible" }
    }
  }
  private func managers() async throws -> [NETunnelProviderManager] {
    try await withCheckedThrowingContinuation { continuation in
      NETunnelProviderManager.loadAllFromPreferences { values, error in
        if let error { continuation.resume(throwing: error) } else { continuation.resume(returning: values ?? []) }
      }
    }
  }
  private func manager(_ configurationId: String) async throws -> NETunnelProviderManager? {
    let all = try await managers()
    let own = all.filter { ($0.protocolConfiguration as? NETunnelProviderProtocol)?.providerBundleIdentifier == PacketCapture.providerBundle }
    guard own.allSatisfy({ ($0.protocolConfiguration as? NETunnelProviderProtocol)?.providerConfiguration?["configurationId"] as? String == configurationId }) else {
      throw ViloxError.invalid("IOS_PACKET_OTHER_OWN_VPN_CONFIGURATION")
    }
    guard own.count <= 1 else { throw ViloxError.invalid("IOS_PACKET_CONFIGURATION_DUPLICATED") }
    return own.first
    // loadAll enumerates this App's managers only. It is never recorded as
    // proof that another App has no VPN; OS consent/start errors remain facts.
  }
  private let absentConfigurationHash = PacketCapture.sha256(Data("absent".utf8))
  private func configurationHash(_ manager: NETunnelProviderManager?) throws -> String {
    guard let manager else { return absentConfigurationHash }
    guard let configuration = manager.protocolConfiguration as? NETunnelProviderProtocol else { throw ViloxError.invalid("IOS_PACKET_CONFIGURATION_TYPE_CHANGED") }
    guard manager.onDemandRules?.isEmpty ?? true, configuration.username == nil,
          configuration.passwordReference == nil, configuration.identityReference == nil,
          configuration.identityData == nil, configuration.identityDataPassword == nil,
          configuration.proxySettings == nil else {
      throw ViloxError.invalid("IOS_PACKET_CONFIGURATION_EXTERNALLY_CHANGED")
    }
    if #available(iOS 18.0, *), configuration.sliceUUID != nil {
      throw ViloxError.invalid("IOS_PACKET_CONFIGURATION_EXTERNALLY_CHANGED")
    }
    var value: [String: Any] = ["enabled": manager.isEnabled, "onDemandEnabled": manager.isOnDemandEnabled,
      "description": manager.localizedDescription ?? "", "providerBundleIdentifier": configuration.providerBundleIdentifier ?? "",
      "serverAddress": configuration.serverAddress ?? "", "providerConfiguration": configuration.providerConfiguration ?? [:],
      "includeAllNetworks": configuration.includeAllNetworks, "excludeLocalNetworks": configuration.excludeLocalNetworks,
      "disconnectOnSleep": configuration.disconnectOnSleep, "enforceRoutes": configuration.enforceRoutes]
    if #available(iOS 16.4, *) {
      value["excludeAPNs"] = configuration.excludeAPNs
      value["excludeCellularServices"] = configuration.excludeCellularServices
    }
    if #available(iOS 17.4, *) { value["excludeDeviceCommunication"] = configuration.excludeDeviceCommunication }
    return PacketCapture.sha256(try JSONSerialization.data(withJSONObject: value, options: [.sortedKeys, .withoutEscapingSlashes]))
  }
  @available(iOS 17.4, *)
  private func configure(_ manager: NETunnelProviderManager, configurationId: String, plan: IOSPacketTunnelPlan? = nil) {
    let configuration = NETunnelProviderProtocol()
    configuration.providerBundleIdentifier = PacketCapture.providerBundle
    configuration.serverAddress = plan?.engineIdentity ?? "Vilox Agent"
    var settings = ["configurationId": configurationId, "profileKind": "vilox-test"]
    if let plan {
      settings["ownerEpoch"] = plan.sourceIdentity.ownerEpoch
      settings["configurationLeaseId"] = plan.configurationLeaseId
      configuration.includeAllNetworks = plan.includeAllNetworks
      configuration.excludeLocalNetworks = plan.excludeLocalNetworks
      configuration.excludeDeviceCommunication = plan.excludeDeviceCommunication
      configuration.excludeAPNs = plan.excludeAPNs
      configuration.excludeCellularServices = plan.excludeCellularServices
    }
    configuration.providerConfiguration = settings
    configuration.disconnectOnSleep = false
    manager.protocolConfiguration = configuration
    manager.localizedDescription = "Vilox Agent"
    manager.isOnDemandEnabled = false
    manager.isEnabled = true
  }
  @available(iOS 17.4, *)
  private func persistentConfigurationHash(_ configurationId: String) throws -> String {
    let idle = NETunnelProviderManager()
    configure(idle, configurationId: configurationId)
    return try configurationHash(idle)
  }
  private func requireInactive(_ selected: NETunnelProviderManager, hash: String) throws {
    guard selected.connection.status == .disconnected, try configurationHash(selected) == hash else {
      throw ViloxError.invalid("IOS_PACKET_INACTIVE_CONFIGURATION_MISMATCH")
    }
  }
  private func unavailable(_ request: NativeNetworkCaptureRoutingRequest, reason: String) -> [String: Any] {
    ["deviceId": request.deviceId, "preparationId": request.preparationId, "platform": "ios", "permission": "unknown",
      "iosPacketTunnel": ["supported": false, "minimumOSVersion": "17.4", "systemVPNStatus": "unknown", "unavailableReason": reason]]
  }
  private func route(_ handoff: PacketCaptureHandoff, journal: CaptureJournal) async throws {
    guard let request = handoff.routingRequest else { throw ViloxError.invalid("IOS_PACKET_ROUTING_REQUEST_MISSING") }
    guard #available(iOS 17.4, *) else {
      _ = try journal.routingResult(handoff.id, value: unavailable(request, reason: "IOS_PACKET_REQUIRES_IOS_17_4")); return
    }
    guard let delivery = request.iosPacketTunnelDeliveryIdentity else { throw ViloxError.invalid("IOS_PACKET_DELIVERY_MISSING") }
    try PacketCapture.validateDelivery(delivery, agent: .main)
    let installation = try journal.installation()
    let existing = try await manager(installation.configurationId)
    let persistentHash = try persistentConfigurationHash(installation.configurationId)
    let lease = try request.owner.flatMap { try journal.lease($0.networkSessionId) }
    if let lease, lease.state != "restored" {
      guard lease.state == "retained-inactive", lease.activeCaptureKey == nil, lease.restoreRequest == nil,
            lease.persistentConfigurationObserved, let existing, let hash = lease.configurationHash else {
        throw ViloxError.invalid("IOS_PACKET_CONFIGURATION_LEASE_NOT_INACTIVE")
      }
      try requireInactive(existing, hash: hash)
    } else if let existing {
      try requireInactive(existing, hash: persistentHash)
    }
    let baselineHash = lease?.state != "restored" ? lease?.baselineHash : nil
    let source: [String: Any] = ["delivery": try jsonObject(PacketCapture.bytes(delivery)), "configurationId": installation.configurationId,
      "appGroupId": PacketCapture.group, "ownerEpoch": installation.ownerEpoch]
    _ = try journal.routingResult(handoff.id, value: ["deviceId": request.deviceId, "preparationId": request.preparationId,
      "platform": "ios", "permission": existing == nil ? "required" : "granted", "iosPacketTunnel": ["supported": true,
      "minimumOSVersion": "17.4", "sourceIdentity": source, "configurationBaselineHash": try baselineHash ?? configurationHash(existing),
      "persistentConfigurationHash": persistentHash,
      "systemVPNStatus": status(existing?.connection.status ?? .invalid), "osStatusObservedAt": PacketCapture.now(),
      "configurationPresence": existing == nil ? "absent" : "present", "configurationObservedAt": PacketCapture.now()]])
    selectedManager = existing
  }
  private func observeCapture(_ key: String, selected: NETunnelProviderManager?, lease: PacketConfigurationLease?, journal: CaptureJournal) throws {
    let at = PacketCapture.now()
    try journal.update(key) { value in
      value.systemVPNStatus = status(selected?.connection.status ?? .invalid); value.osStatusObservedAt = at
      value.configurationPresence = selected == nil ? "absent" : "present"; value.configurationObservedAt = at
      if let lease { value.configurationLeaseSnapshot = try JSONDecoder().decode(JSONValue.self, from: jsonBytes(lease.facts())) }
    }
  }
  private func consent(_ key: String, requestId: String, journal: CaptureJournal) async throws {
    guard #available(iOS 17.4, *) else { throw ViloxError.invalid("IOS_PACKET_REQUIRES_IOS_17_4") }
    let record = try journal.record(key)
    guard !record.generationFenced, let authorization = record.operations[requestId]?.authorization,
          authorization.policyHash == record.plan.authorizationPolicyHash,
          try PacketCapture.authorizationPolicyHash(record.plan) == authorization.policyHash else {
      throw ViloxError.invalid("IOS_PACKET_CONNECTION_AUTHORIZATION_REQUIRED")
    }
    let configurationId = record.plan.sourceIdentity.configurationId
    let persistentHash = try persistentConfigurationHash(configurationId)
    guard persistentHash == record.plan.persistentConfigurationHash else {
      throw ViloxError.invalid("IOS_PACKET_PERSISTENT_CONFIGURATION_CHANGED")
    }
    let existing = try await manager(configurationId)
    let previousLease = try journal.lease(record.plan.configurationLeaseId)
    let selected: NETunnelProviderManager
    if let lease = previousLease {
      guard lease.baselineHash == record.plan.configurationBaselineHash,
            try PacketCapture.same(lease.sourceIdentity, record.plan.sourceIdentity),
            lease.state == "retained-inactive", lease.activeCaptureKey == nil, lease.restoreRequest == nil,
            let existing, let hash = lease.configurationHash else {
        throw ViloxError.invalid("IOS_PACKET_CONFIGURATION_LEASE_CHANGED")
      }
      try requireInactive(existing, hash: hash)
      if lease.authorizationPolicyHash == record.plan.authorizationPolicyHash {
        try journal.update(key) { value in
          value.permission = "granted"
          value.configurationAppliedHash = lease.configurationHash; value.state = value.generationFenced ? "retiring" : "prepared"
          value.operations[requestId]?.stage = value.generationFenced ? "failed" : "completed"
          value.event("session_configuration_permission_reused")
        }
        try observeCapture(key, selected: existing, lease: lease, journal: journal)
        selectedManager = existing
        return
      }
      selected = existing
    } else {
      guard try configurationHash(existing) == record.plan.configurationBaselineHash else {
        throw ViloxError.invalid("IOS_PACKET_CONFIGURATION_BASELINE_CHANGED")
      }
      if let existing { try requireInactive(existing, hash: persistentHash) }
      let original = PacketConfigurationLease(leaseId: record.plan.configurationLeaseId, networkSessionId: record.owner.networkSessionId,
        sourceIdentity: record.plan.sourceIdentity, baselineHash: record.plan.configurationBaselineHash,
        authorizationPolicyHash: nil, persistentConfigurationObserved: existing != nil,
        state: "unknown", operations: [:])
      _ = try journal.createLease(original)
      if let existing { selected = existing }
      else { selected = try await installPersistentConfiguration(configurationId, hash: persistentHash, key: key, requestId: requestId, leaseId: original.leaseId, journal: journal) }
    }
    configure(selected, configurationId: configurationId, plan: record.plan)
    let proposedHash = try configurationHash(selected)
    let leaseId = record.plan.configurationLeaseId
    try journal.updateLease(leaseId) { lease in
      lease.proposedConfigurationHash = proposedHash
      lease.authorizationPolicyHash = nil
    }
    try journal.update(key) { value in
      guard !value.generationFenced else { throw ViloxError.invalid("IOS_PACKET_GENERATION_FENCED") }
      value.state = "consent_required"
      value.event("approved_configuration_policy_update_requested")
    }
    try await save(selected, key: key, journal: journal)
    guard let applied = try await manager(configurationId) else {
      throw ViloxError.invalid("IOS_PACKET_CONFIGURATION_SAVE_NOT_OBSERVED")
    }
    try requireInactive(applied, hash: proposedHash)
    let appliedHash = try configurationHash(applied)
    try journal.updateLease(leaseId) { lease in
      lease.configurationHash = appliedHash; lease.observedAt = PacketCapture.now(); lease.state = "retained-inactive"
      lease.authorizationPolicyHash = record.plan.authorizationPolicyHash
    }
    try journal.update(key) { value in
      value.permission = "granted"; value.state = value.generationFenced ? "retiring" : "prepared"
      value.configurationAppliedHash = appliedHash; value.operations[requestId]?.stage = value.generationFenced ? "failed" : "completed"
      value.event("approved_configuration_policy_observed")
    }
    try observeCapture(key, selected: applied, lease: try journal.lease(leaseId), journal: journal)
    selectedManager = applied
  }
  @available(iOS 17.4, *)
  private func installPersistentConfiguration(_ configurationId: String, hash: String, key: String,
                                              requestId: String, leaseId: String, journal: CaptureJournal) async throws -> NETunnelProviderManager {
    let selected = NETunnelProviderManager()
    configure(selected, configurationId: configurationId)
    try journal.updateLease(leaseId) { $0.persistentConfigurationInstallRequested = true }
    try journal.update(key) { value in
      guard !value.generationFenced else { throw ViloxError.invalid("IOS_PACKET_GENERATION_FENCED") }
      value.consentRequestId = requestId; value.consentState = "pending"; value.state = "consent_required"
      value.event("system_consent_requested")
    }
    try await save(selected, key: key, journal: journal, observesSystemConsent: true)
    guard let installed = try await manager(configurationId) else {
      throw ViloxError.invalid("IOS_PACKET_PERSISTENT_CONFIGURATION_NOT_OBSERVED")
    }
    try requireInactive(installed, hash: hash)
    try journal.updateLease(leaseId) { $0.persistentConfigurationObserved = true }
    try journal.update(key) { $0.event("system_consent_observed") }
    return installed
  }
  private func start(_ key: String, requestId: String, journal: CaptureJournal) async throws {
    guard #available(iOS 17.4, *) else { throw ViloxError.invalid("IOS_PACKET_REQUIRES_IOS_17_4") }
    let record = try journal.record(key)
    guard !record.generationFenced, let lease = try journal.lease(record.plan.configurationLeaseId),
          lease.state == "retained-inactive", lease.activeCaptureKey == nil, lease.persistentConfigurationObserved,
          lease.authorizationPolicyHash == record.plan.authorizationPolicyHash,
          let selected = try await manager(record.plan.sourceIdentity.configurationId),
          try configurationHash(selected) == lease.configurationHash, !selected.isOnDemandEnabled,
          selected.connection.status == .disconnected, let session = selected.connection as? NETunnelProviderSession else {
      throw ViloxError.invalid("IOS_PACKET_CONFIGURATION_LEASE_CHANGED")
    }
    try journal.updateLease(lease.leaseId) { value in value.activeCaptureKey = key; value.state = "held" }
    selectedManager = selected
    try journal.update(key) { value in value.state = "starting"; value.event("os_start_requested") }
    try await waitStatus(selected, expected: .connected, budget: 30) {
      try session.startTunnel(options: ["captureKey": key as NSString, "requestId": requestId as NSString, "planHash": record.planHash as NSString])
    }
    try observeCapture(key, selected: selected, lease: try journal.lease(lease.leaseId), journal: journal)
    try journal.update(key) { $0.event("os_connected_observed") }
    summary = "This iPhone connection uses the paired computer"
  }
  private func stop(_ key: String, requestId: String, journal: CaptureJournal) async throws {
    let record = try journal.record(key)
    let configurationId = record.plan.sourceIdentity.configurationId
    let selected = try await manager(configurationId)
    let hash = try configurationHash(selected)
    let currentLease = try journal.lease(record.plan.configurationLeaseId)
    if currentLease == nil || (currentLease?.state == "unknown" && currentLease?.persistentConfigurationObserved == false && hash == record.plan.configurationBaselineHash) {
      guard record.providerRunId == nil, hash == record.plan.configurationBaselineHash,
            selected == nil || selected?.connection.status == .disconnected else { throw ViloxError.invalid("IOS_PACKET_UNACQUIRED_BASELINE_CHANGED") }
      try observeCapture(key, selected: selected, lease: nil, journal: journal)
      try journal.update(key) { value in
        value.packetPumpState = "retired"; value.carrierState = "closed"; value.token = nil
        value.configurationRestored = false
        let facts: [String: Any] = ["leaseId": record.plan.configurationLeaseId, "networkSessionId": record.owner.networkSessionId,
          "configurationId": record.plan.sourceIdentity.configurationId, "baselineHash": record.plan.configurationBaselineHash,
          "state": "not-acquired", "configurationHash": hash, "observedAt": PacketCapture.now()]
        value.configurationLeaseSnapshot = try JSONDecoder().decode(JSONValue.self, from: jsonBytes(facts))
        value.operations[requestId]?.stage = "completed"
        if value.operations[requestId]?.kind == "stop" { value.closureStopRequestId = requestId }
        value.state = value.operations[requestId]?.kind == "source_fence" ? "retiring" : "closed"
        value.event("unacquired_configuration_baseline_observed")
      }
      return
    }
    guard let lease = currentLease, lease.state != "restored", let selected,
          hash == lease.configurationHash || hash == lease.proposedConfigurationHash ||
            ((lease.persistentConfigurationInstallRequested || lease.persistentConfigurationObserved) && hash == record.plan.persistentConfigurationHash),
          !selected.isOnDemandEnabled,
          lease.activeCaptureKey == nil || lease.activeCaptureKey == key else { throw ViloxError.invalid("IOS_PACKET_CONFIGURATION_LEASE_EXTERNALLY_CHANGED") }
    selectedManager = selected
    try journal.update(key) { value in value.state = "stopping"; value.event("os_stop_requested") }
    if selected.connection.status == .connected || selected.connection.status == .reasserting,
       let session = selected.connection as? NETunnelProviderSession {
      let message: [String: Any] = ["kind": "stop", "requestId": requestId, "owner": try jsonObject(PacketCapture.bytes(record.owner)), "planHash": record.planHash]
      do { try await providerStopMessage(session, bytes: jsonBytes(message)) }
      catch { try journal.update(key) { $0.event("provider_stop_ack_unavailable", detail: String(describing: error)) } }
    }
    selected.connection.stopVPNTunnel()
    try await waitStatus(selected, expected: .disconnected, budget: 30)
    guard let inactive = try await manager(configurationId) else { throw ViloxError.invalid("IOS_PACKET_RETAINED_CONFIGURATION_CHANGED") }
    try requireInactive(inactive, hash: hash)
    try journal.updateLease(lease.leaseId) { value in
      value.activeCaptureKey = nil; value.state = "retained-inactive"; value.configurationHash = hash; value.observedAt = PacketCapture.now()
      if hash == record.plan.persistentConfigurationHash { value.persistentConfigurationObserved = true }
    }
    try observeCapture(key, selected: inactive, lease: try journal.lease(lease.leaseId), journal: journal)
    selectedManager = inactive
    try journal.update(key) { value in
      if value.providerRunId == nil { value.packetPumpState = "retired"; value.carrierState = "closed" }
      value.configurationRestored = false; value.configurationRestoredHash = nil
      value.operations[requestId]?.stage = "completed"
      if value.operations[requestId]?.kind == "stop" { value.closureStopRequestId = requestId }
      let retired = value.packetPumpState == "retired" && value.carrierState == "closed"
      value.state = retired ? (value.operations[requestId]?.kind == "source_fence" ? "retiring" : "closed") : "unresolved"
      value.token = nil; value.event("runtime_stopped_configuration_retained_inactive")
    }
    canStop = false
  }
  private func restoreSession(_ request: NativeIOSConfigurationRestoreRequest, journal: CaptureJournal) async throws {
    guard #available(iOS 17.4, *) else { throw ViloxError.invalid("IOS_PACKET_REQUIRES_IOS_17_4") }
    guard let lease = try journal.lease(request.leaseId), lease.activeCaptureKey == nil else { throw ViloxError.invalid("IOS_PACKET_CONFIGURATION_LEASE_RUNTIME_ACTIVE") }
    try PacketCapture.validateDelivery(request.sourceIdentity.delivery, agent: .main)
    let configurationId = lease.sourceIdentity.configurationId
    let persistentHash = try persistentConfigurationHash(configurationId)
    guard request.persistentConfigurationHash == persistentHash,
          lease.baselineHash == absentConfigurationHash || lease.baselineHash == persistentHash else {
      throw ViloxError.invalid("IOS_PACKET_CONFIGURATION_BASELINE_CHANGED")
    }
    let existing = try await manager(configurationId)
    let expectedHash: String
    if let existing {
      let currentHash = try configurationHash(existing)
      guard existing.connection.status == .disconnected, !existing.isOnDemandEnabled,
            currentHash == lease.configurationHash || currentHash == lease.proposedConfigurationHash ||
              (currentHash == persistentHash && (lease.baselineHash == persistentHash || lease.persistentConfigurationInstallRequested)) else {
        throw ViloxError.invalid("IOS_PACKET_CONFIGURATION_EXTERNALLY_CHANGED")
      }
      expectedHash = persistentHash
      if currentHash != persistentHash {
        configure(existing, configurationId: configurationId)
        try await save(existing)
      }
    } else {
      guard lease.baselineHash == absentConfigurationHash, !lease.persistentConfigurationObserved else {
        throw ViloxError.invalid("IOS_PACKET_CONFIGURATION_EXTERNALLY_CHANGED")
      }
      expectedHash = absentConfigurationHash
    }
    let restored = try await manager(configurationId), at = PacketCapture.now()
    let restoredHash = try configurationHash(restored)
    guard restoredHash == expectedHash, restored == nil || restored?.connection.status == .disconnected else {
      throw ViloxError.invalid("IOS_PACKET_CONFIGURATION_RESTORE_MISMATCH")
    }
    try journal.updateLease(lease.leaseId) { value in
      value.state = "restored"; value.configurationHash = restoredHash; value.observedAt = at
      value.operations[request.requestId]?.stage = "completed"
      let result: [String: Any] = ["protocolVersion": "2.0.0", "deviceId": request.deviceId, "preparationId": request.preparationId,
        "requestId": request.requestId, "networkSessionId": request.networkSessionId, "leaseId": request.leaseId,
        "sourceIdentity": try jsonObject(PacketCapture.bytes(request.sourceIdentity)), "baselineHash": request.baselineHash,
        "operation": ["requestId": request.requestId, "kind": "configuration-restore", "state": "completed"],
        "configurationLease": value.facts(), "configurationRestored": true, "configurationRestoredHash": restoredHash, "systemVPNStatus": status(restored?.connection.status ?? .invalid), "osStatusObservedAt": at,
        "configurationPresence": restored == nil ? "absent" : "present", "configurationObservedAt": at]
      value.restoreResult = try JSONDecoder().decode(JSONValue.self, from: jsonBytes(result))
    }
    selectedManager = restored
  }
  private func save(_ manager: NETunnelProviderManager) async throws {
    try await withCheckedThrowingContinuation { (continuation: CheckedContinuation<Void, Error>) in
      manager.saveToPreferences { error in if let error { continuation.resume(throwing: error) } else { continuation.resume() } }
    }
  }
  private func save(_ manager: NETunnelProviderManager, key: String, journal: CaptureJournal,
                    observesSystemConsent: Bool = false) async throws {
    let saveError: Error?
    do { try await save(manager); saveError = nil }
    catch { saveError = error }
    try journal.update(key) { value in
      if observesSystemConsent { value.consentState = "observed" }
      value.event("configuration_save_callback_observed", detail: saveError == nil ? "returned-success" : "returned-error")
    }
    if let saveError { throw saveError }
  }
  private func waitStatus(_ manager: NETunnelProviderManager, expected: NEVPNStatus, budget: TimeInterval, begin: (() throws -> Void)? = nil) async throws {
    try await withCheckedThrowingContinuation { (continuation: CheckedContinuation<Void, Error>) in
      var observer: NSObjectProtocol?
      var finished = false
      var observedStartTransition = false
      func finish(_ error: Error? = nil) {
        guard !finished else { return }; finished = true
        if let observer { NotificationCenter.default.removeObserver(observer) }
        if let error { continuation.resume(throwing: error) } else { continuation.resume() }
      }
      func inspect() {
        let current = manager.connection.status
        if current == expected { finish() }
        else if expected == .connected && (current == .connecting || current == .disconnecting || current == .reasserting) {
          observedStartTransition = true
        } else if observedStartTransition && (current == .disconnected || current == .invalid) {
          finish(ViloxError.invalid("IOS_PACKET_OS_START_FAILED"))
        }
      }
      observer = NotificationCenter.default.addObserver(forName: .NEVPNStatusDidChange, object: manager.connection, queue: .main) { _ in inspect() }
      // startTunnel returns before the first status update. The existing
      // disconnected status does not settle this start request.
      do { try begin?() } catch { finish(error); return }
      inspect()
      DispatchQueue.main.asyncAfter(deadline: .now() + budget) { finish(ViloxError.invalid("IOS_PACKET_OS_STATUS_UNRESOLVED")) }
    }
  }
  private func providerStopMessage(_ session: NETunnelProviderSession, bytes: Data) async throws {
    let expected = try jsonObject(bytes)
    try await withCheckedThrowingContinuation { (continuation: CheckedContinuation<Void, Error>) in
      var finished = false
      func finish(_ error: Error? = nil) {
        guard !finished else { return }; finished = true
        if let error { continuation.resume(throwing: error) } else { continuation.resume() }
      }
      do {
        try session.sendProviderMessage(bytes) { data in
          DispatchQueue.main.async {
            guard let data, let value = try? jsonObject(data), value["packetPumpState"] as? String == "retired",
                  value["requestId"] as? String == expected["requestId"] as? String,
                  value["planHash"] as? String == expected["planHash"] as? String else {
              finish(ViloxError.invalid("IOS_PACKET_PROVIDER_STOP_UNCONFIRMED")); return
            }
            finish()
          }
        }
      } catch { finish(error) }
      DispatchQueue.main.asyncAfter(deadline: .now() + 30) { finish(ViloxError.invalid("IOS_PACKET_PROVIDER_STOP_UNRESOLVED")) }
    }
  }
  func stopFromApp() {
    guard !busy, let selectedKey else { return }
    do {
      let journal = try CaptureJournal(), record = try journal.record(selectedKey)
      let requestId = "agent-user-stop:" + UUID().uuidString.lowercased()
      let request = NativeNetworkCaptureStopRequest(protocolVersion: "2.0.0", owner: record.owner, requestId: requestId, planHash: record.planHash, timeoutMs: 30000)
      _ = try journal.admit(selectedKey, owner: record.owner, requestId: requestId, planHash: record.planHash, kind: "stop", request: request)
      let handoff = PacketCaptureHandoff(id: requestId, kind: "stop", captureKey: selectedKey, requestId: requestId, routingRequest: nil)
      try journal.saveForeground(PacketForegroundRecord(handoff: handoff, restoreBundleId: PacketCapture.agentBundle,
        stage: "activated", activationDispatched: false, activationConfirmed: true, restoreDispatched: nil, restoreConfirmed: nil, observedAt: PacketCapture.now()))
      try journal.enqueue(handoff)
      try admitForeground(handoff)
    } catch { summary = "Stop is unresolved; check the original connection on the computer" }
  }
  private func status(_ value: NEVPNStatus) -> String {
    switch value {
    case .invalid: return "invalid"
    case .disconnected: return "disconnected"
    case .connecting: return "connecting"
    case .connected: return "connected"
    case .reasserting: return "reasserting"
    case .disconnecting: return "disconnecting"
    @unknown default: return "unknown"
    }
  }
  private func updateDisplay() {
    if let selectedManager {
      vpnStatus = status(selectedManager.connection.status)
      canStop = selectedKey != nil && (selectedManager.connection.status == .connected || selectedManager.connection.status == .connecting || selectedManager.connection.status == .reasserting)
      if selectedManager.connection.status == .disconnected { summary = "Vilox VPN is disconnected. Remove its profile in iPhone Settings to revoke access." }
    } else { vpnStatus = "Not configured"; canStop = false; summary = "Ready for the paired computer" }
  }
}
