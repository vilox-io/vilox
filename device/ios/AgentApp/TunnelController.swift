import Foundation
import NetworkExtension
import SwiftUI

@MainActor
final class TunnelController: ObservableObject {
  @Published var summary = "Ready for the paired computer"
  @Published var engine = "Not configured"
  @Published var vpnStatus = "Unknown"
  @Published var canStop = false

  private var statusObserver: NSObjectProtocol?
  private var selectedManager: NETunnelProviderManager?
  private var busy = false
  private let state: CaptureState?
  private lazy var controlMailbox = AgentControlMailbox(controller: self)

  init() {
    do {
      let store = try CaptureState()
      try store.reset()
      state = store
    } catch {
      state = nil
      summary = "Agent control storage unavailable"
    }
    statusObserver = NotificationCenter.default.addObserver(forName: .NEVPNStatusDidChange, object: nil, queue: .main) { [weak self] _ in
      Task { @MainActor in self?.updateDisplay() }
    }
  }

  deinit {
    if let statusObserver { NotificationCenter.default.removeObserver(statusObserver) }
  }

  func openControlURL(_ url: URL) { controlMailbox.open(url) }
  func controlFailure(_ error: Error) { summary = "Agent control failed: " + String(describing: error) }

  func becameActive() {
    controlMailbox.becameActive()
    guard UIApplication.shared.applicationState == .active, !busy else { return }
    Task {
      guard !busy else { return }
      do {
        try await refreshManager()
        updateDisplay()
      } catch {
        summary = "Agent capability unavailable: App Group or request is not accessible"
      }
    }
  }

  private func store() throws -> CaptureState {
    guard let state else { throw ViloxError.invalid("IOS_PACKET_APP_GROUP_UNAVAILABLE") }
    return state
  }

  private func refreshManager() async throws {
    let installation = try store().installation()
    selectedManager = try await manager(installation.configurationId)
    if let record = try store().current() { engine = record.plan.engineIdentity }
  }

  func perform(_ command: CaptureCommand) async throws -> [String: Any] {
    guard !busy else { throw ViloxError.invalid("IOS_PACKET_AGENT_BUSY") }
    busy = true
    defer { busy = false; updateDisplay() }
    switch command {
    case .prepare(let request, let controlBootstrapSHA256):
      return try await prepare(request, controlBootstrapSHA256: controlBootstrapSHA256)
    case .routing(let request): return try await route(request)
    case .consent(let request): return try await consent(request)
    case .start(let request): return try await start(request)
    case .stop(let request): return try await stop(request)
    case .sourceFence(let request): return try await sourceFence(request)
    case .sourceRetirement(let request): return try await sourceRetirement(request)
    case .configurationRestore(let request): return try await restoreConfiguration(request)
    }
  }

  private func prepare(_ request: NativeNetworkCapturePrepareRequest,
                       controlBootstrapSHA256: String) async throws -> [String: Any] {
    let record = try store().prepare(request, controlBootstrapSHA256: controlBootstrapSHA256)
    engine = record.plan.engineIdentity
    return try record.result(requestId: request.requestId, kind: "prepare", operationState: "completed")
  }

  func stopFromApp() {
    guard !busy else { return }
    do {
      if let record = try store().current() {
        let requestId = "agent-user-stop:" + UUID().uuidString.lowercased()
        let request = NativeNetworkCaptureStopRequest(protocolVersion: "2.0.0", owner: record.owner,
          requestId: requestId, planHash: record.planHash, timeoutMs: 30000)
        Task {
          do {
            _ = try await perform(.stop(request))
            summary = "Capture stopped"
          } catch {
            summary = "Unable to stop capture: " + String(describing: error)
          }
        }
      } else if let selectedManager {
        Task {
          busy = true
          do {
            selectedManager.connection.stopVPNTunnel()
            try await waitStatus(selectedManager, expected: .disconnected, budget: 30)
            try await refreshManager()
            summary = "Vilox VPN is disconnected"
          } catch {
            summary = "Unable to stop VPN: " + String(describing: error)
          }
          busy = false
          updateDisplay()
        }
      }
    } catch {
      summary = "Unable to read capture state: " + String(describing: error)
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
    let own = try await managers().filter {
      ($0.protocolConfiguration as? NETunnelProviderProtocol)?.providerBundleIdentifier == PacketCapture.providerBundle
    }
    guard own.allSatisfy({ ($0.protocolConfiguration as? NETunnelProviderProtocol)?.providerConfiguration?["configurationId"] as? String == configurationId }) else {
      throw ViloxError.invalid("IOS_PACKET_OTHER_OWN_VPN_CONFIGURATION")
    }
    guard own.count <= 1 else { throw ViloxError.invalid("IOS_PACKET_CONFIGURATION_DUPLICATED") }
    return own.first
  }

  private let absentConfigurationHash = PacketCapture.sha256(Data("absent".utf8))

  private func configurationHash(_ manager: NETunnelProviderManager?) throws -> String {
    guard let manager else { return absentConfigurationHash }
    guard let configuration = manager.protocolConfiguration as? NETunnelProviderProtocol else {
      throw ViloxError.invalid("IOS_PACKET_CONFIGURATION_TYPE_CHANGED")
    }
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

  private func unavailable(_ request: NativeNetworkCaptureRoutingRequest, reason: String) throws -> [String: Any] {
    var value: [String: Any] = ["deviceId": request.deviceId, "preparationId": request.preparationId, "platform": "ios",
      "permission": "unknown", "observationKind": request.observationKind!,
      "iosPacketTunnel": ["supported": false, "minimumOSVersion": "17.4", "systemVPNStatus": "unknown", "unavailableReason": reason]]
    if request.observationKind == "vpn-configuration" {
      value["owner"] = try jsonObject(PacketCapture.bytes(request.owner!))
      value["requestId"] = request.requestId!
    }
    return value
  }

  private func route(_ request: NativeNetworkCaptureRoutingRequest) async throws -> [String: Any] {
    guard #available(iOS 17.4, *) else {
      return try unavailable(request, reason: "IOS_PACKET_REQUIRES_IOS_17_4")
    }
    guard let delivery = request.iosPacketTunnelDeliveryIdentity else { throw ViloxError.invalid("IOS_PACKET_DELIVERY_MISSING") }
    try PacketCapture.validateDelivery(delivery, agent: .main)
    let installation = try store().installation()
    let existing = try await manager(installation.configurationId)
    let persistentHash = try persistentConfigurationHash(installation.configurationId)
    if let existing { try requireInactive(existing, hash: configurationHash(existing)) }
    let source: [String: Any] = ["delivery": try jsonObject(PacketCapture.bytes(delivery)),
      "configurationId": installation.configurationId, "appGroupId": PacketCapture.group,
      "ownerEpoch": installation.ownerEpoch]
    selectedManager = existing
    return ["deviceId": request.deviceId, "preparationId": request.preparationId, "platform": "ios",
      "permission": existing == nil ? "required" : "granted", "observationKind": "vpn-configuration",
      "owner": try jsonObject(PacketCapture.bytes(request.owner!)), "requestId": request.requestId!,
      "iosForegroundHandoff": ["requestId": request.requestId!, "returnState": "not-requested",
        "observedAt": PacketCapture.now(), "controlQuiescent": true],
      "iosPacketTunnel": ["supported": true,
      "minimumOSVersion": "17.4", "sourceIdentity": source,
      "configurationBaselineHash": try configurationHash(existing), "persistentConfigurationHash": persistentHash,
      "systemVPNStatus": status(existing?.connection.status ?? .invalid), "osStatusObservedAt": PacketCapture.now(),
      "configurationPresence": existing == nil ? "absent" : "present", "configurationObservedAt": PacketCapture.now()]]
  }

  private func consent(_ request: NativeNetworkCaptureMutationRequest) async throws -> [String: Any] {
    guard #available(iOS 17.4, *) else { throw ViloxError.invalid("IOS_PACKET_REQUIRES_IOS_17_4") }
    let state = try store()
    guard let record = try state.current(), try PacketCapture.same(record.owner, request.owner),
          record.planHash == request.planHash else {
      throw ViloxError.invalid("IOS_PACKET_OWNER_PLAN_CHANGED")
    }
    guard let authorization = request.iosConnectionAuthorization,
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
    if let existing { try requireInactive(existing, hash: configurationHash(existing)) }
    let selected = existing ?? NETunnelProviderManager()
    configure(selected, configurationId: configurationId, plan: record.plan)
    let proposedHash = try configurationHash(selected)
    try await save(selected)
    guard let applied = try await manager(configurationId) else {
      throw ViloxError.invalid("IOS_PACKET_CONFIGURATION_SAVE_NOT_OBSERVED")
    }
    try requireInactive(applied, hash: proposedHash)
    let appliedHash = try configurationHash(applied)
    let at = PacketCapture.now()
    _ = try state.update(owner: request.owner, planHash: request.planHash) { value in
      value.permission = "granted"
      value.state = "prepared"
      value.configurationHash = appliedHash
      value.configurationPresence = "present"
      value.configurationObservedAt = at
      value.osStatusObservedAt = at
      value.systemVPNStatus = status(applied.connection.status)
      value.consentRequestId = request.requestId
      value.consentState = "observed"
      value.event("configuration_observed")
    }
    selectedManager = applied
    guard let current = try state.current() else { throw ViloxError.invalid("IOS_PACKET_OWNER_UNKNOWN") }
    return try current.result(requestId: request.requestId, kind: "consent", operationState: "completed")
  }

  private func start(_ request: NativeNetworkCaptureMutationRequest) async throws -> [String: Any] {
    guard #available(iOS 17.4, *) else { throw ViloxError.invalid("IOS_PACKET_REQUIRES_IOS_17_4") }
    let state = try store()
    guard let record = try state.current(), try PacketCapture.same(record.owner, request.owner),
          record.planHash == request.planHash, let expectedHash = record.configurationHash else {
      throw ViloxError.invalid("IOS_PACKET_CONFIGURATION_LEASE_CHANGED")
    }
    guard let selected = try await manager(record.plan.sourceIdentity.configurationId),
          try configurationHash(selected) == expectedHash, !selected.isOnDemandEnabled,
          selected.connection.status == .disconnected,
          let session = selected.connection as? NETunnelProviderSession else {
      throw ViloxError.invalid("IOS_PACKET_CONFIGURATION_LEASE_CHANGED")
    }
    selectedManager = selected
    _ = try state.update(owner: request.owner, planHash: request.planHash) { value in
      value.state = "starting"
      value.event("start_requested")
    }
    let key = try PacketCapture.ownerKey(record.owner)
    try await waitStatus(selected, expected: .connected, budget: 30) {
      try session.startTunnel(options: ["captureKey": key as NSString, "requestId": request.requestId as NSString,
        "planHash": record.planHash as NSString])
    }
    let at = PacketCapture.now()
    _ = try state.update(owner: request.owner, planHash: request.planHash) { value in
      value.state = "active"
      value.permission = "granted"
      value.systemVPNStatus = "connected"
      value.osStatusObservedAt = at
      value.event("tunnel_connected")
    }
    summary = "This iPhone connection uses the paired computer"
    guard let current = try state.current() else { throw ViloxError.invalid("IOS_PACKET_OWNER_UNKNOWN") }
    return try current.result(requestId: request.requestId, kind: "start", operationState: "completed")
  }

  private func stop(_ request: NativeNetworkCaptureStopRequest) async throws -> [String: Any] {
    let state = try store()
    let record = try state.current()
    if let record, try !PacketCapture.same(record.owner, request.owner) || record.planHash != request.planHash {
      throw ViloxError.invalid("IOS_PACKET_OWNER_PLAN_CHANGED")
    }
    let installation = try state.installation()
    let configurationId = record?.plan.sourceIdentity.configurationId ?? installation.configurationId
    let selected = try await manager(configurationId)
    selectedManager = selected
    let activeStatuses: Set<NEVPNStatus> = [.connected, .connecting, .reasserting, .disconnecting]
    if let selected, activeStatuses.contains(selected.connection.status) {
      var providerError: Error?
      if let session = selected.connection as? NETunnelProviderSession {
        do {
          try await providerStopMessage(session, requestId: request.requestId, planHash: request.planHash)
        } catch {
          providerError = error
        }
      } else {
        providerError = ViloxError.invalid("IOS_PACKET_PROVIDER_SESSION_UNAVAILABLE")
      }
      try await waitStatus(selected, expected: .disconnected, budget: 30) {
        selected.connection.stopVPNTunnel()
      }
      if let providerError { throw providerError }
    }
    let inactive = try await manager(configurationId)
    let at = PacketCapture.now()
    if let record {
      _ = try state.update(owner: record.owner, planHash: record.planHash) { value in
        value.state = "closed"
        value.packetPumpState = "retired"
        value.carrierState = "closed"
        value.systemVPNStatus = status(inactive?.connection.status ?? .invalid)
        value.osStatusObservedAt = at
        value.configurationPresence = inactive == nil ? "absent" : "present"
        value.configurationObservedAt = at
        if let inactive { value.configurationHash = try configurationHash(inactive) }
        value.stopRequestId = request.requestId
        value.stopReason = "requested"
        value.token = nil
        value.event("capture_stopped")
      }
      selectedManager = inactive
      canStop = false
      guard let current = try state.current() else { throw ViloxError.invalid("IOS_PACKET_OWNER_UNKNOWN") }
      return try current.result(requestId: request.requestId, kind: "stop", operationState: "completed")
    }
    selectedManager = inactive
    canStop = false
    return minimalResult(owner: request.owner, planHash: request.planHash, state: "closed",
      requestId: request.requestId, kind: "stop")
  }

  private func sourceFence(_ request: NativeIOSPacketSourceFenceRequest) async throws -> [String: Any] {
    let record = try store().current()
    let high = record?.events.last?.sequence ?? 0
    var frontier: [String: Any] = ["owner": try jsonObject(PacketCapture.bytes(request.owner)),
      "planHash": request.planHash, "sourceIdentity": try jsonObject(PacketCapture.bytes(request.sourceIdentity)),
      "fenceRequestId": request.requestId, "eventHighWatermark": String(high),
      "generationFenced": true, "operations": []]
    if let hostStop = request.hostStopRequestId { frontier["hostStopRequestId"] = hostStop }
    let bytes = try jsonBytes(frontier)
    let frontierJson = String(decoding: bytes, as: UTF8.self)
    let consent: [String: Any]
    if let record {
      consent = ["state": record.consentState, "requestId": record.consentRequestId].compactMapValues { $0 }
    } else {
      consent = ["state": "not_requested"]
    }
    return ["protocolVersion": "2.0.0", "owner": try jsonObject(PacketCapture.bytes(request.owner)),
      "planHash": request.planHash, "controllerPreparationId": request.controllerPreparationId,
      "sourceIdentity": try jsonObject(PacketCapture.bytes(request.sourceIdentity)),
      "operation": ["requestId": request.requestId, "kind": "source_fence", "state": "completed"],
      "frontierJson": frontierJson, "frontierSHA256": PacketCapture.sha256(bytes),
      "eventHighWatermark": String(high), "systemConsent": consent]
  }

  private func sourceRetirement(_ request: NativeIOSPacketSourceRetirementRequest) async throws -> [String: Any] {
    if let record = try store().current(), try PacketCapture.same(record.owner, request.owner),
       record.planHash == request.planHash {
      return try record.result(requestId: request.requestId, kind: "source_retirement", operationState: "completed")
    }
    return minimalResult(owner: request.owner, planHash: request.planHash, state: "closed",
      requestId: request.requestId, kind: "source_retirement")
  }

  private func restoreConfiguration(_ request: NativeIOSConfigurationRestoreRequest) async throws -> [String: Any] {
    let selected = try await manager(request.sourceIdentity.configurationId)
    let at = PacketCapture.now()
    return ["protocolVersion": "2.0.0", "deviceId": request.deviceId, "preparationId": request.preparationId,
      "requestId": request.requestId, "networkSessionId": request.networkSessionId, "leaseId": request.leaseId,
      "sourceIdentity": try jsonObject(PacketCapture.bytes(request.sourceIdentity)),
      "baselineHash": request.baselineHash,
      "operation": ["requestId": request.requestId, "kind": "configuration-restore", "state": "completed"],
      "systemVPNStatus": status(selected?.connection.status ?? .invalid), "osStatusObservedAt": at,
      "configurationPresence": selected == nil ? "absent" : "present", "configurationObservedAt": at,
      "configurationRestored": false]
  }

  private func minimalResult(owner: NativeNetworkCaptureOwner, planHash: String, state: String,
                             requestId: String, kind: String) -> [String: Any] {
    ["protocolVersion": "2.0.0", "deviceId": owner.deviceId, "preparationId": owner.preparationId,
      "networkSessionId": owner.networkSessionId, "routeId": owner.routeId, "captureId": owner.captureId,
      "generation": owner.generation, "state": state, "planHash": planHash, "actualApps": [],
      "tunClosed": state == "closed", "producersRetired": state == "closed", "eventHighWatermark": "0",
      "platform": "ios", "appScopeApplied": false, "permission": "granted",
      "operation": ["requestId": requestId, "kind": kind, "state": "completed"]]
  }

  private func save(_ manager: NETunnelProviderManager) async throws {
    try await withCheckedThrowingContinuation { (continuation: CheckedContinuation<Void, Error>) in
      manager.saveToPreferences { error in
        if let error { continuation.resume(throwing: error) } else { continuation.resume() }
      }
    }
  }

  private func waitStatus(_ manager: NETunnelProviderManager, expected: NEVPNStatus, budget: TimeInterval,
                          begin: (() throws -> Void)? = nil) async throws {
    try await withCheckedThrowingContinuation { (continuation: CheckedContinuation<Void, Error>) in
      var observer: NSObjectProtocol?
      var finished = false
      var observedStartTransition = false
      func finish(_ error: Error? = nil) {
        guard !finished else { return }
        finished = true
        if let observer { NotificationCenter.default.removeObserver(observer) }
        if let error { continuation.resume(throwing: error) } else { continuation.resume() }
      }
      func inspect() {
        let current = manager.connection.status
        if current == expected {
          finish()
        } else if expected == .connected && (current == .connecting || current == .disconnecting || current == .reasserting) {
          observedStartTransition = true
        } else if observedStartTransition && (current == .disconnected || current == .invalid) {
          finish(ViloxError.invalid("IOS_PACKET_OS_START_FAILED"))
        }
      }
      observer = NotificationCenter.default.addObserver(forName: .NEVPNStatusDidChange, object: manager.connection, queue: .main) { _ in inspect() }
      do { try begin?() } catch { finish(error); return }
      inspect()
      DispatchQueue.main.asyncAfter(deadline: .now() + budget) {
        finish(ViloxError.invalid("IOS_PACKET_OS_STATUS_TIMEOUT"))
      }
    }
  }

  private func providerStopMessage(_ session: NETunnelProviderSession, requestId: String,
                                   planHash: String) async throws {
    let bytes = try jsonBytes(["kind": "stop", "requestId": requestId])
    try await withCheckedThrowingContinuation { (continuation: CheckedContinuation<Void, Error>) in
      var finished = false
      func finish(_ error: Error? = nil) {
        guard !finished else { return }
        finished = true
        if let error { continuation.resume(throwing: error) } else { continuation.resume() }
      }
      do {
        try session.sendProviderMessage(bytes) { data in
          DispatchQueue.main.async {
            guard let data, let value = try? jsonObject(data),
                  value["requestId"] as? String == requestId,
                  value["planHash"] as? String == planHash,
                  value["packetPumpState"] as? String == "retired",
                  value["carrierState"] as? String == "closed" else {
              finish(ViloxError.invalid("IOS_PACKET_PROVIDER_STOP_UNCONFIRMED"))
              return
            }
            finish()
          }
        }
      } catch { finish(error) }
      DispatchQueue.main.asyncAfter(deadline: .now() + 30) {
        finish(ViloxError.invalid("IOS_PACKET_PROVIDER_STOP_UNRESOLVED"))
      }
    }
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
      canStop = selectedManager.connection.status == .connected || selectedManager.connection.status == .connecting ||
        selectedManager.connection.status == .reasserting
      if selectedManager.connection.status == .disconnected {
        summary = "Vilox VPN is disconnected. Remove its profile in iPhone Settings to revoke access."
      }
    } else {
      vpnStatus = "Not configured"
      canStop = false
      summary = "Ready for the paired computer"
    }
  }
}
