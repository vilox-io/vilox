import Foundation
import CryptoKit
import Darwin

// The generated native DTOs are the wire contract. The shared current-capture
// record stores these exact values for the Agent and PacketTunnel processes.
enum PacketCapture {
  static let group = "group.dev.vilox.agent"
  static let agentBundle = "dev.vilox.agent"
  static let providerBundle = "dev.vilox.agent.packet-tunnel"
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
