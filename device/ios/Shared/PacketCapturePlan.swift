import Foundation
import CryptoKit
import Darwin

// The generated native DTOs are the wire contract. The shared journal stores
// these exact values for the App, extension and independent XCTest process.
enum PacketCapture {
  static let group = "group.dev.vilox.agent"
  static let agentBundle = "dev.vilox.agent"
  static let providerBundle = "dev.vilox.agent.packet-tunnel"
  static let notification = "dev.vilox.agent.capture-command" as CFString
  static func bytes<T: Encodable>(_ value: T) throws -> Data {
    let encoder = JSONEncoder()
    encoder.outputFormatting = [.sortedKeys, .withoutEscapingSlashes]
    return try encoder.encode(value)
  }
  static func sha256(_ data: Data) -> String { SHA256.hash(data: data).map { String(format: "%02x", $0) }.joined() }
  static func same<T: Encodable>(_ left: T, _ right: T) throws -> Bool { try bytes(left) == bytes(right) }
  static func now() -> String { ISO8601DateFormatter().string(from: Date()) }
  static func ownerKey(_ owner: NativeNetworkCaptureOwner) throws -> String { sha256(try bytes(owner)) }
  static func planHash(owner: NativeNetworkCaptureOwner, plan: IOSPacketTunnelPlan) throws -> String {
    struct Binding: Encodable { let owner: NativeNetworkCaptureOwner; let iosPacketTunnelPlan: IOSPacketTunnelPlan }
    return sha256(try bytes(Binding(owner: owner, iosPacketTunnelPlan: plan)))
  }
  static func carrierHost(_ endpoint: String) throws -> String {
    let host: String
    if endpoint.hasPrefix("["), let close = endpoint.firstIndex(of: "]") {
      host = String(endpoint[endpoint.index(after: endpoint.startIndex)..<close])
    } else if let colon = endpoint.lastIndex(of: ":") { host = String(endpoint[..<colon]) }
    else { throw ViloxError.invalid("IOS_PACKET_LITERAL_ENDPOINT_REQUIRED") }
    var buffer = [CChar](repeating: 0, count: Int(INET6_ADDRSTRLEN))
    var ipv4 = in_addr(), ipv6 = in6_addr()
    if inet_pton(AF_INET, host, &ipv4) == 1 {
      guard inet_ntop(AF_INET, &ipv4, &buffer, socklen_t(buffer.count)) != nil else { throw ViloxError.invalid("IOS_PACKET_LITERAL_ENDPOINT_REQUIRED") }
    } else if inet_pton(AF_INET6, host, &ipv6) == 1 {
      guard inet_ntop(AF_INET6, &ipv6, &buffer, socklen_t(buffer.count)) != nil else { throw ViloxError.invalid("IOS_PACKET_LITERAL_ENDPOINT_REQUIRED") }
    } else { throw ViloxError.invalid("IOS_PACKET_LITERAL_ENDPOINT_REQUIRED") }
    return String(cString: buffer)
  }
  static func authorizationPolicyHash(_ plan: IOSPacketTunnelPlan) throws -> String {
    var projection = try jsonObject(bytes(plan))
    projection.removeValue(forKey: "authorizationPolicyHash")
    projection.removeValue(forKey: "carrierTokenSHA256")
    projection["carrierAddress"] = try carrierHost(plan.carrierAddress)
    return sha256(try JSONSerialization.data(withJSONObject: projection, options: [.sortedKeys, .withoutEscapingSlashes]))
  }
  static func executableHash(_ bundle: Bundle) throws -> String {
    guard let path = bundle.executableURL else { throw ViloxError.invalid("IOS_PACKET_EXECUTABLE_MISSING") }
    return sha256(try Data(contentsOf: path, options: .mappedIfSafe))
  }
  static func validateDelivery(_ delivery: IOSPacketTunnelDeliveryIdentity, agent: Bundle) throws {
    guard delivery.agentBundleId == agentBundle, delivery.providerBundleId == providerBundle,
          agent.bundleIdentifier == agentBundle,
          try executableHash(agent) == delivery.agentExecutableSHA256,
          let extensionBundle = Bundle(url: agent.bundleURL.appendingPathComponent("PlugIns/ViloxPacketTunnel.appex")),
          extensionBundle.bundleIdentifier == providerBundle,
          try executableHash(extensionBundle) == delivery.providerExecutableSHA256 else {
      throw ViloxError.invalid("IOS_PACKET_DELIVERY_IDENTITY_CHANGED")
    }
    // Signer hashes are the paired host's verified installation receipt. iOS
    // has no public SecCode API to re-observe the own signing certificate.
  }
  static func validateProvider(_ plan: IOSPacketTunnelPlan, bundle: Bundle) throws {
    guard plan.sourceIdentity.delivery.providerBundleId == bundle.bundleIdentifier,
          try executableHash(bundle) == plan.sourceIdentity.delivery.providerExecutableSHA256,
          plan.sourceIdentity.appGroupId == group,
          plan.captureScope.kind == "connection", plan.routingMethod == "destination-ip",
          plan.carrierTLS.version == "tls13", plan.carrierTLS.protocol == "vilox-ip-v1",
          plan.includeAllNetworks, !plan.excludeLocalNetworks, plan.excludeDeviceCommunication,
          plan.mtu == 1280 else { throw ViloxError.invalid("IOS_PACKET_PLAN_UNSUPPORTED") }
  }
  static func family(_ packet: Data, maximum: Int = 1500) throws -> NSNumber {
    guard packet.count >= 20, packet.count <= maximum else { throw ViloxError.invalid("IOS_PACKET_IP_LENGTH_INVALID") }
    switch packet[0] >> 4 {
    case 4:
      let header = Int(packet[0] & 15) * 4
      guard header >= 20, header <= packet.count, Int(packet[2]) * 256 + Int(packet[3]) == packet.count else {
        throw ViloxError.invalid("IOS_PACKET_IPV4_LENGTH_INVALID")
      }
      return NSNumber(value: AF_INET)
    case 6:
      guard packet.count >= 40, Int(packet[4]) * 256 + Int(packet[5]) + 40 == packet.count else {
        throw ViloxError.invalid("IOS_PACKET_IPV6_LENGTH_INVALID")
      }
      return NSNumber(value: AF_INET6)
    default: throw ViloxError.invalid("IOS_PACKET_IP_VERSION_INVALID")
    }
  }
}

struct PacketInstallationIdentity: Codable {
  let configurationId: String
  let ownerEpoch: String
}

struct PacketCaptureOperation: Codable {
  let requestId: String
  let kind: String
  let fingerprint: String
  var foregroundSettled: Bool = false
  var stage: String // admitted -> applying -> completed/failed; applying is never replayed.
  var error: String?
  var authorization: IOSConnectionAuthorization?
}

struct PacketCaptureEvent: Codable {
  let sequence: Int
  let at: String
  let kind: String
  let detail: String?
}

struct PacketCaptureRecord: Codable {
  let controlBootstrapSHA256: String
  let owner: NativeNetworkCaptureOwner
  let plan: IOSPacketTunnelPlan
  let planHash: String
  var token: String?
  var state: String
  var permission: String
  var operations: [String: PacketCaptureOperation]
  var events: [PacketCaptureEvent]
  var providerRunId: String?
  var packetPumpState: String
  var carrierState: String
  var systemVPNStatus: String
  var osStatusObservedAt: String?
  var journalObservedAt: String
  var stopReason: String?
  var configurationRestored: Bool
  var configurationRestoredHash: String?
  var configurationLeaseSnapshot: JSONValue?
  var configurationAppliedHash: String?
  var error: String?
  var generationFenced: Bool = false
  var sourceFence: NativeIOSPacketSourceFenceRequest?
  var sourceFrontierJson: String?
  var sourceTermination: IOSPacketSourceRetirementProof?
  var closureStopRequestId: String?
  var configurationPresence: String = "unknown"
  var configurationObservedAt: String?
  var consentRequestId: String?
  var consentState: String = "not_requested"

  mutating func event(_ kind: String, detail: String? = nil) {
    let at = PacketCapture.now()
    events.append(PacketCaptureEvent(sequence: events.count + 1, at: at, kind: kind, detail: detail))
    journalObservedAt = at
  }

  func result(requestId: String? = nil, journalOnly: Bool = false) throws -> [String: Any] {
    var facts: [String: Any] = ["sourceIdentity": try jsonObject(PacketCapture.bytes(plan.sourceIdentity)),
      "systemVPNStatus": (journalOnly && state != "closed") ? "unknown" : systemVPNStatus, "journalObservedAt": journalObservedAt,
      "packetPumpState": packetPumpState, "carrierState": carrierState, "configurationRestored": configurationRestored, "configurationPresence": configurationPresence]
    if let configurationLeaseSnapshot { facts["configurationLease"] = try jsonObject(PacketCapture.bytes(configurationLeaseSnapshot)) }
    else { facts["configurationLease"] = ["leaseId": plan.configurationLeaseId, "networkSessionId": owner.networkSessionId,
      "configurationId": plan.sourceIdentity.configurationId, "baselineHash": plan.configurationBaselineHash, "state": "not-acquired"] }
    if let configurationObservedAt { facts["configurationObservedAt"] = configurationObservedAt }
    if let providerRunId { facts["providerRunId"] = providerRunId }
    if let osStatusObservedAt { facts["osStatusObservedAt"] = osStatusObservedAt }
    if let stopReason { facts["stopReason"] = stopReason }
    if let configurationRestoredHash { facts["configurationRestoredHash"] = configurationRestoredHash }
    var value: [String: Any] = ["protocolVersion": "2.0.0", "deviceId": owner.deviceId,
      "preparationId": owner.preparationId, "networkSessionId": owner.networkSessionId,
      "routeId": owner.routeId, "captureId": owner.captureId, "generation": owner.generation,
      "state": state, "planHash": planHash, "actualApps": [], "tunClosed": packetPumpState == "retired",
      "producersRetired": packetPumpState == "retired", "eventHighWatermark": String(events.count),
      "platform": "ios", "appScopeApplied": false, "permission": permission,
      "iosPacketTunnel": facts]
    var consent: [String: Any] = ["state": consentState]
    if let consentRequestId { consent["requestId"] = consentRequestId }
    value["systemConsent"] = consent
    let requestedStop = requestId.flatMap { operations[$0] }.flatMap { $0.kind == "stop" && $0.stage == "completed" ? $0 : nil }
    let closingStop = closureStopRequestId.flatMap { operations[$0] }
    if state == "closed", let stop = requestedStop ?? closingStop {
      value["admissionProof"] = ["generation": owner.generation, "planHash": planHash,
        "stopRequestId": stop.requestId, "basis": providerRunId == nil ? "fenced_before_admission" : "admitted_producers_drained"]
    }
    if state == "closed", let sourceTermination {
      var proof: [String: Any] = ["generation": owner.generation, "planHash": planHash,
        "basis": "ios_packet_source_retired_and_generation_fenced", "iosSourceRetirement": try jsonObject(PacketCapture.bytes(sourceTermination))]
      if let stopRequestId = sourceFence?.hostStopRequestId { proof["stopRequestId"] = stopRequestId }
      value["admissionProof"] = proof
    }
    if let error { value["error"] = error }
    if let requestId, let operation = operations[requestId] {
      value["operation"] = ["requestId": requestId, "kind": operation.kind,
        "state": ["completed", "failed"].contains(operation.stage) ? operation.stage : "running"]
    }
    return value
  }
}

struct PacketCaptureHandoff: Codable {
  let id: String
  let kind: String
  let captureKey: String?
  let requestId: String?
  let routingRequest: NativeNetworkCaptureRoutingRequest?
  var configurationRestoreRequest: NativeIOSConfigurationRestoreRequest? = nil
}

struct PacketForegroundRecord: Codable {
  let handoff: PacketCaptureHandoff
  var restoreBundleId: String?
  var stage: String
  var activationDispatched: Bool?
  var activationConfirmed: Bool?
  var restoreDispatched: Bool?
  var restoreConfirmed: Bool?
  var controlQuiescent: Bool? = nil
  var observedAt: String
}

struct PacketConfigurationLease: Codable {
  let leaseId: String
  let networkSessionId: String
  let sourceIdentity: IOSPacketTunnelSourceIdentity
  let baselineHash: String
  var authorizationPolicyHash: String?
  let originalExisted: Bool?
  let originalProtocol: Data?
  let originalDescription: String?
  let originalEnabled: Bool?
  let originalOnDemand: Bool?
  let consentRequestId: String?
  var state: String
  var configurationHash: String?
  var proposedConfigurationHash: String?
  var observedAt: String?
  var activeCaptureKey: String?
  var operations: [String: PacketCaptureOperation]
  var restoreRequest: NativeIOSConfigurationRestoreRequest?
  var restoreResult: JSONValue?
  func facts() -> [String: Any] {
    var value: [String: Any] = ["leaseId": leaseId, "networkSessionId": networkSessionId,
      "configurationId": sourceIdentity.configurationId, "baselineHash": baselineHash, "state": state]
    if let configurationHash { value["configurationHash"] = configurationHash }
    if let observedAt { value["observedAt"] = observedAt }
    return value
  }
}
