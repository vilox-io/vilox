import Foundation

enum CaptureCommand {
  case prepare(NativeNetworkCapturePrepareRequest, controlBootstrapSHA256: String)
  case routing(NativeNetworkCaptureRoutingRequest)
  case consent(NativeNetworkCaptureMutationRequest)
  case start(NativeNetworkCaptureMutationRequest)
  case stop(NativeNetworkCaptureStopRequest)
  case sourceFence(NativeIOSPacketSourceFenceRequest)
  case sourceRetirement(NativeIOSPacketSourceRetirementRequest)
  case configurationRestore(NativeIOSConfigurationRestoreRequest)
}

// Agent-owned network control. Every mutation performs its actual effect and
// returns that result; there is no durable intent or recovery replay.
final class PacketCaptureControl {
  private let bootstrapSHA256: String
  private let deviceId: String
  private let preparationId: String
  private let validator: SchemaValidator
  private let state: CaptureState
  private let perform: (CaptureCommand, @escaping (Result<[String: Any], Error>) -> Void) -> Void

  init(config: [String: Any], validator: SchemaValidator,
       perform: @escaping (CaptureCommand, @escaping (Result<[String: Any], Error>) -> Void) -> Void) throws {
    bootstrapSHA256 = try required(config, "controlBootstrapSHA256")
    deviceId = try required(config, "deviceId")
    preparationId = try required(config, "preparationId")
    self.validator = validator
    state = try CaptureState()
    self.perform = perform
  }

  static func schema(_ method: String) -> String? {
    switch method {
    case "configuration-restore": return "NativeIOSConfigurationRestoreRequest"
    case "routing": return "NativeNetworkCaptureRoutingRequest"
    case "prepare": return "NativeNetworkCapturePrepareRequest"
    case "consent", "start": return "NativeNetworkCaptureMutationRequest"
    case "stop": return "NativeNetworkCaptureStopRequest"
    case "status": return "NativeNetworkCaptureStatusRequest"
    case "events": return "NativeNetworkCaptureEventsRequest"
    case "source-fence": return "NativeIOSPacketSourceFenceRequest"
    case "source-observe": return "NativeIOSPacketSourceObserveRequest"
    case "source-events": return "NativeIOSPacketSourceEventsRequest"
    case "source-retirement": return "NativeIOSPacketSourceRetirementRequest"
    default: return nil
    }
  }

  func handle(_ method: String, params: [String: Any], completion: @escaping (Result<[String: Any], Error>) -> Void) throws {
    guard let schema = Self.schema(method) else { throw ViloxError.invalid("IOS_PACKET_ENDPOINT_UNKNOWN") }
    try validator.validate(schema, params)
    let data = try jsonBytes(params)

    if method == "configuration-restore" {
      let request = try JSONDecoder().decode(NativeIOSConfigurationRestoreRequest.self, from: data)
      guard request.deviceId == deviceId, request.controllerPreparationId == preparationId,
            (request.queryOnly || request.preparationId == preparationId) else {
        throw ViloxError.invalid("IOS_PACKET_CONFIGURATION_LEASE_IDENTITY_CHANGED")
      }
      perform(.configurationRestore(request), completion)
      return
    }

    if method == "routing" {
      let request = try JSONDecoder().decode(NativeNetworkCaptureRoutingRequest.self, from: data)
      guard request.deviceId == deviceId, request.preparationId == preparationId, request.platform == "ios" else {
        throw ViloxError.invalid("IOS_PACKET_DEVICE_PREPARATION_CHANGED")
      }
      if request.observationKind == "source-identity" {
        let installation = try state.installation()
        guard let delivery = request.iosPacketTunnelDeliveryIdentity else { throw ViloxError.invalid("IOS_PACKET_DELIVERY_MISSING") }
        let supported: Bool
        if #available(iOS 17.4, *) { supported = true } else { supported = false }
        var facts: [String: Any] = ["supported": supported, "minimumOSVersion": "17.4", "systemVPNStatus": "unknown"]
        if supported {
          facts["sourceIdentity"] = ["delivery": try jsonObject(PacketCapture.bytes(delivery)),
            "configurationId": installation.configurationId, "appGroupId": PacketCapture.group,
            "ownerEpoch": installation.ownerEpoch]
        } else {
          facts["unavailableReason"] = "IOS_PACKET_REQUIRES_IOS_17_4"
        }
        completion(.success(["deviceId": deviceId, "preparationId": preparationId, "platform": "ios",
          "permission": "unknown", "observationKind": "source-identity", "iosPacketTunnel": facts]))
        return
      }
      guard let owner = request.owner else { throw ViloxError.invalid("IOS_PACKET_OBSERVATION_OWNER_REQUIRED") }
      try checkOwner(owner)
      perform(.routing(request), completion)
      return
    }

    if method == "prepare" {
      let request = try JSONDecoder().decode(NativeNetworkCapturePrepareRequest.self, from: data)
      try checkOwner(request.owner)
      guard request.platform == "ios" else { throw ViloxError.invalid("IOS_PACKET_PLATFORM_REQUIRED") }
      perform(.prepare(request, controlBootstrapSHA256: bootstrapSHA256), completion)
      return
    }

    if method == "status" {
      let request = try JSONDecoder().decode(NativeNetworkCaptureStatusRequest.self, from: data)
      try checkOwner(request.owner)
      guard let record = try state.current(), try PacketCapture.same(record.owner, request.owner) else {
        throw ViloxError.invalid("IOS_PACKET_OWNER_UNKNOWN")
      }
      completion(.success(try record.result()))
      return
    }

    if method == "events" {
      let request = try JSONDecoder().decode(NativeNetworkCaptureEventsRequest.self, from: data)
      try checkOwner(request.owner)
      completion(.success(try events(owner: request.owner, after: request.after, limit: request.limit)))
      return
    }

    if method.hasPrefix("source-") {
      let owner = try JSONDecoder().decode(NativeNetworkCaptureOwner.self, from: jsonBytes(params["owner"]!))
      let identity = try JSONDecoder().decode(IOSPacketTunnelSourceIdentity.self, from: jsonBytes(params["sourceIdentity"]!))
      guard owner.deviceId == deviceId, params["controllerPreparationId"] as? String == preparationId,
            let planHash = params["planHash"] as? String else {
        throw ViloxError.invalid("IOS_PACKET_CONTROLLER_PREPARATION_CHANGED")
      }
      if method == "source-events" {
        let request = try JSONDecoder().decode(NativeIOSPacketSourceEventsRequest.self, from: data)
        completion(.success(try events(owner: owner, after: request.after, limit: request.limit)))
        return
      }
      if method == "source-observe" {
        guard let record = try state.current(), try PacketCapture.same(record.owner, owner),
              record.planHash == planHash, try PacketCapture.same(record.plan.sourceIdentity, identity) else {
          throw ViloxError.invalid("IOS_PACKET_SOURCE_IDENTITY_CHANGED")
        }
        let request = try JSONDecoder().decode(NativeIOSPacketSourceObserveRequest.self, from: data)
        completion(.success(["protocolVersion": "2.0.0", "owner": try jsonObject(PacketCapture.bytes(owner)),
          "planHash": planHash, "controllerPreparationId": preparationId,
          "sourceIdentity": try jsonObject(PacketCapture.bytes(identity)), "requestId": request.requestId,
          "capture": try record.result()]))
        return
      }
      if method == "source-retirement" {
        let request = try JSONDecoder().decode(NativeIOSPacketSourceRetirementRequest.self, from: data)
        perform(.sourceRetirement(request), completion)
        return
      }
      let request = try JSONDecoder().decode(NativeIOSPacketSourceFenceRequest.self, from: data)
      perform(.sourceFence(request), completion)
      return
    }

    if method == "stop" {
      let request = try JSONDecoder().decode(NativeNetworkCaptureStopRequest.self, from: data)
      try checkOwner(request.owner)
      perform(.stop(request), completion)
      return
    }

    let request = try JSONDecoder().decode(NativeNetworkCaptureMutationRequest.self, from: data)
    try checkOwner(request.owner)
    if method == "consent" {
      guard request.iosConnectionAuthorization != nil else {
        throw ViloxError.invalid("IOS_PACKET_CONNECTION_AUTHORIZATION_REQUIRED")
      }
      perform(.consent(request), completion)
    } else {
      perform(.start(request), completion)
    }
  }

  private func checkOwner(_ owner: NativeNetworkCaptureOwner) throws {
    guard owner.deviceId == deviceId, owner.preparationId == preparationId else {
      throw ViloxError.invalid("IOS_PACKET_DEVICE_PREPARATION_CHANGED")
    }
  }

  private func events(owner: NativeNetworkCaptureOwner, after: String, limit: Int64) throws -> [String: Any] {
    guard let after = Int(after), after >= 0 else { throw ViloxError.invalid("IOS_PACKET_EVENT_WATERMARK_INVALID") }
    let record = try state.current()
    let source = record.flatMap { try? PacketCapture.same($0.owner, owner) } == true ? record!.events : []
    let selected = source.filter { $0.sequence > after }.prefix(Int(limit))
    let events: [[String: Any]] = try selected.map { event in
      let bytes = try PacketCapture.bytes(event)
      return ["sequence": String(event.sequence), "eventJson": String(decoding: bytes, as: UTF8.self),
        "sha256": PacketCapture.sha256(bytes)]
    }
    return ["protocolVersion": "2.0.0", "owner": try jsonObject(PacketCapture.bytes(owner)),
      "eventHighWatermark": String(source.last?.sequence ?? 0), "events": events,
      "nextAfter": String(selected.last?.sequence ?? after)]
  }
}
