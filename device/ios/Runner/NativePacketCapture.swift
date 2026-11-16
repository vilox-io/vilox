import Foundation
import XCTest
import Darwin

// The Runner controls foreground handoffs only. Its process/session lifetime
// never substitutes for the PacketTunnel extension's independent incarnation.
final class NativePacketCapture {
  private let deviceId: String
  private let preparationId: String
  private let validator: SchemaValidator
  private let journal: CaptureJournal
  private let foreground: (PacketCaptureHandoff, @escaping (Result<String?, Error>) -> Void) -> Void
  private let restore: (PacketCaptureHandoff, String?, @escaping (Error?) -> Void) -> Void

  init(config: [String: Any], validator: SchemaValidator,
       foreground: @escaping (PacketCaptureHandoff, @escaping (Result<String?, Error>) -> Void) -> Void,
       restore: @escaping (PacketCaptureHandoff, String?, @escaping (Error?) -> Void) -> Void) throws {
    deviceId = try required(config, "deviceId"); preparationId = try required(config, "preparationId")
    self.validator = validator; journal = try CaptureJournal()
    self.foreground = foreground; self.restore = restore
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
            (request.queryOnly || request.preparationId == preparationId), request.leaseId == request.networkSessionId else { throw ViloxError.invalid("IOS_PACKET_CONFIGURATION_LEASE_IDENTITY_CHANGED") }
      let admitted = try journal.admitConfigurationRestore(request)
      guard admitted else { completion(.success(try journal.configurationRestoreResult(request))); return }
      let handoff = PacketCaptureHandoff(id: request.requestId, kind: "configuration-restore", captureKey: nil,
        requestId: request.requestId, routingRequest: nil, configurationRestoreRequest: request)
      try journal.enqueue(handoff)
      handoffToAgent(handoff, budget: 30, settled: {
        let value = try self.journal.configurationRestoreResult(request, forSettlement: true)
        guard let operation = value["operation"] as? [String: Any], ["completed", "failed"].contains(operation["state"] as? String ?? "") else { return nil }
        return value
      }, completion: completion)
      return
    }
    if method == "routing" {
      let request = try JSONDecoder().decode(NativeNetworkCaptureRoutingRequest.self, from: data)
      guard request.deviceId == deviceId, request.preparationId == preparationId, request.platform == "ios" else {
        throw ViloxError.invalid("IOS_PACKET_DEVICE_PREPARATION_CHANGED")
      }
      if request.observationKind == "source-identity" {
        let installation = try journal.installation()
        guard let delivery = request.iosPacketTunnelDeliveryIdentity else { throw ViloxError.invalid("IOS_PACKET_DELIVERY_MISSING") }
        let supported: Bool
        if #available(iOS 17.4, *) { supported = true } else { supported = false }
        var facts: [String: Any] = ["supported": supported, "minimumOSVersion": "17.4", "systemVPNStatus": "unknown"]
        if supported {
          facts["sourceIdentity"] = ["delivery": try jsonObject(PacketCapture.bytes(delivery)), "configurationId": installation.configurationId,
            "appGroupId": PacketCapture.group, "ownerEpoch": installation.ownerEpoch]
        } else { facts["unavailableReason"] = "IOS_PACKET_REQUIRES_IOS_17_4" }
        completion(.success(["deviceId": deviceId, "preparationId": preparationId, "platform": "ios", "permission": "unknown",
          "observationKind": "source-identity", "iosPacketTunnel": facts]))
        return
      }
      guard let requestId = request.requestId, let owner = request.owner else { throw ViloxError.invalid("IOS_PACKET_OBSERVATION_OWNER_REQUIRED") }
      try checkOwner(owner)
      let handoff = PacketCaptureHandoff(id: requestId, kind: "routing", captureKey: nil, requestId: requestId, routingRequest: request)
      let original = try journal.routingResult(requestId)
      let priorForeground = try journal.foregroundRecord(requestId)
      if request.queryOnly == true || priorForeground != nil || original != nil {
        if let priorForeground {
          guard priorForeground.handoff.kind == "routing", let prior = priorForeground.handoff.routingRequest,
                prior.deviceId == request.deviceId, prior.preparationId == request.preparationId, prior.requestId == requestId,
                try PacketCapture.same(prior.owner, request.owner),
                try PacketCapture.same(prior.iosPacketTunnelDeliveryIdentity, request.iosPacketTunnelDeliveryIdentity) else {
            throw ViloxError.invalid("IOS_PACKET_OBSERVATION_REQUEST_ID_REUSE")
          }
        }
        var value: [String: Any]
        if let original { value = original }
        else {
          value = ["deviceId": deviceId, "preparationId": preparationId, "platform": "ios", "permission": "unknown",
            "observationKind": "vpn-configuration", "owner": try jsonObject(PacketCapture.bytes(owner)), "requestId": requestId,
            "iosPacketTunnel": ["supported": false, "minimumOSVersion": "17.4", "systemVPNStatus": "unknown",
              "unavailableReason": "IOS_PACKET_OBSERVATION_UNSETTLED"]]
        }
        guard value["deviceId"] as? String == deviceId, value["preparationId"] as? String == preparationId,
              value["platform"] as? String == "ios" else { throw ViloxError.invalid("IOS_PACKET_OBSERVATION_REQUEST_ID_REUSE") }
        if let originalOwner = value["owner"] {
          guard try jsonBytes(originalOwner) == jsonBytes(params["owner"]!) else { throw ViloxError.invalid("IOS_PACKET_OBSERVATION_REQUEST_ID_REUSE") }
        } else if original != nil && priorForeground == nil { throw ViloxError.invalid("IOS_PACKET_OBSERVATION_REQUEST_ID_REUSE") }
        if let originalId = value["requestId"] as? String, originalId != requestId { throw ViloxError.invalid("IOS_PACKET_OBSERVATION_REQUEST_ID_REUSE") }
        value["observationKind"] = "vpn-configuration"; value["owner"] = try jsonObject(PacketCapture.bytes(owner)); value["requestId"] = requestId
        if let facts = try journal.foregroundFacts(requestId) { value["iosForegroundHandoff"] = facts }
        completion(.success(value))
        return
      }
      try journal.enqueue(handoff)
      handoffToAgent(handoff, budget: 30, settled: { try self.journal.routingResult(requestId) }, completion: completion)
      return
    }
    if method == "prepare" {
      let request = try JSONDecoder().decode(NativeNetworkCapturePrepareRequest.self, from: data)
      try checkOwner(request.owner)
      guard request.platform == "ios" else { throw ViloxError.invalid("IOS_PACKET_PLATFORM_REQUIRED") }
      let record = try journal.prepare(request)
      completion(.success(try record.result(requestId: request.requestId, journalOnly: true)))
      return
    }
    if method == "status" {
      let request = try JSONDecoder().decode(NativeNetworkCaptureStatusRequest.self, from: data)
      try checkOwner(request.owner)
      let key = try PacketCapture.ownerKey(request.owner)
      let read = { () throws -> [String: Any] in
        var value = try self.journal.record(key).result(requestId: request.requestId, journalOnly: true)
        if let requestId = request.requestId, let facts = try self.journal.foregroundFacts(requestId) { value["iosForegroundHandoff"] = facts }
        return value
      }
      let value = try read()
      if request.waitForSettlement == true, let requestId = request.requestId,
         let operation = try journal.record(key).operations[requestId], !["completed", "failed"].contains(operation.stage) {
        wait(budget: 30, settled: {
          let record = try self.journal.record(key)
          guard let operation = record.operations[requestId], ["completed", "failed"].contains(operation.stage) else { return nil }
          return try record.result(requestId: requestId, journalOnly: true)
        }, onTimeout: read, completion: completion)
      } else { completion(.success(value)) }
      return
    }
    if method == "events" {
      let request = try JSONDecoder().decode(NativeNetworkCaptureEventsRequest.self, from: data)
      try checkOwner(request.owner)
      let record = try journal.record(PacketCapture.ownerKey(request.owner))
      guard let after = Int(request.after), after >= 0 else { throw ViloxError.invalid("IOS_PACKET_EVENT_WATERMARK_INVALID") }
      let selected = record.events.filter { $0.sequence > after }.prefix(Int(request.limit))
      let events: [[String: Any]] = try selected.map { event in
        let bytes = try PacketCapture.bytes(event)
        return ["sequence": String(event.sequence), "eventJson": String(decoding: bytes, as: UTF8.self), "sha256": PacketCapture.sha256(bytes)]
      }
      completion(.success(["protocolVersion": "2.0.0", "owner": try jsonObject(PacketCapture.bytes(request.owner)),
        "eventHighWatermark": String(record.events.count), "events": events, "nextAfter": String(selected.last?.sequence ?? after)]))
      return
    }
    if method.hasPrefix("source-") {
      let owner = try JSONDecoder().decode(NativeNetworkCaptureOwner.self, from: jsonBytes(params["owner"]!))
      let identity = try JSONDecoder().decode(IOSPacketTunnelSourceIdentity.self, from: jsonBytes(params["sourceIdentity"]!))
      guard owner.deviceId == deviceId, params["controllerPreparationId"] as? String == preparationId,
            let planHash = params["planHash"] as? String else {
        throw ViloxError.invalid("IOS_PACKET_CONTROLLER_PREPARATION_CHANGED")
      }
      let key = try PacketCapture.ownerKey(owner)
      let original = try journal.sourceRecord(owner: owner, planHash: planHash, identity: identity)
      if method == "source-observe" {
        let request = try JSONDecoder().decode(NativeIOSPacketSourceObserveRequest.self, from: data)
        var capture = try original.result(requestId: request.requestId, journalOnly: false)
        if let facts = try journal.foregroundFacts(request.requestId) { capture["iosForegroundHandoff"] = facts }
        var value: [String: Any] = ["protocolVersion": "2.0.0", "owner": try jsonObject(PacketCapture.bytes(owner)),
          "planHash": planHash, "controllerPreparationId": preparationId, "sourceIdentity": try jsonObject(PacketCapture.bytes(identity)),
          "requestId": request.requestId, "capture": capture]
        if original.sourceFence != nil { value["fence"] = try journal.fenceResult(key) }
        completion(.success(value)); return
      }
      if method == "source-events" {
        let request = try JSONDecoder().decode(NativeIOSPacketSourceEventsRequest.self, from: data)
        guard let after = Int(request.after), after >= 0 else { throw ViloxError.invalid("IOS_PACKET_EVENT_WATERMARK_INVALID") }
        let selected = original.events.filter { $0.sequence > after }.prefix(Int(request.limit))
        let events: [[String: Any]] = try selected.map { event in
          let bytes = try PacketCapture.bytes(event)
          return ["sequence": String(event.sequence), "eventJson": String(decoding: bytes, as: UTF8.self), "sha256": PacketCapture.sha256(bytes)]
        }
        completion(.success(["protocolVersion": "2.0.0", "owner": try jsonObject(PacketCapture.bytes(owner)),
          "eventHighWatermark": String(original.events.count), "events": events, "nextAfter": String(selected.last?.sequence ?? after)])); return
      }
      if method == "source-retirement" {
        let request = try JSONDecoder().decode(NativeIOSPacketSourceRetirementRequest.self, from: data)
        let record = try journal.retireSource(request)
        completion(.success(try record.result(requestId: request.requestId, journalOnly: true))); return
      }
      let request = try JSONDecoder().decode(NativeIOSPacketSourceFenceRequest.self, from: data)
      guard try journal.admitFence(request) else { completion(.success(try journal.fenceResult(key))); return }
      let handoff = PacketCaptureHandoff(id: request.requestId, kind: "source_fence", captureKey: key, requestId: request.requestId, routingRequest: nil)
      try journal.enqueue(handoff)
      handoffToAgent(handoff, budget: 30, settled: {
        let record = try self.journal.record(key)
        guard let operation = record.operations[request.requestId], operation.foregroundSettled, ["completed", "failed"].contains(operation.stage) else { return nil }
        return try self.journal.fenceResult(key)
      }, completion: completion)
      return
    }
    let owner: NativeNetworkCaptureOwner, requestId: String, planHash: String, budget: TimeInterval
    let authorization: IOSConnectionAuthorization?
    let key: String
    let admitted: Bool
    if method == "stop" {
      let request = try JSONDecoder().decode(NativeNetworkCaptureStopRequest.self, from: data)
      owner = request.owner; requestId = request.requestId; planHash = request.planHash; budget = Double(request.timeoutMs) / 1000; authorization = nil
      try checkOwner(owner); key = try PacketCapture.ownerKey(owner)
      admitted = try journal.admit(key, owner: owner, requestId: requestId, planHash: planHash, kind: method, request: request)
    } else {
      let request = try JSONDecoder().decode(NativeNetworkCaptureMutationRequest.self, from: data)
      owner = request.owner; requestId = request.requestId; planHash = request.planHash; budget = 30; authorization = request.iosConnectionAuthorization
      try checkOwner(owner); key = try PacketCapture.ownerKey(owner)
      admitted = try journal.admit(key, owner: owner, requestId: requestId, planHash: planHash, kind: method, request: request, authorization: authorization)
    }
    guard admitted else { completion(.success(try journal.record(key).result(requestId: requestId, journalOnly: true))); return }
    let handoff = PacketCaptureHandoff(id: requestId, kind: method, captureKey: key, requestId: requestId, routingRequest: nil)
    try journal.enqueue(handoff)
    handoffToAgent(handoff, budget: budget, settled: {
      let record = try self.journal.record(key)
      guard let operation = record.operations[requestId], operation.foregroundSettled, ["completed", "failed"].contains(operation.stage),
            (method != "start" || operation.stage == "failed" || record.systemVPNStatus == "connected") else { return nil }
      return try record.result(requestId: requestId, journalOnly: false)
    }, completion: completion)
  }
  private func checkOwner(_ owner: NativeNetworkCaptureOwner) throws {
    guard owner.deviceId == deviceId, owner.preparationId == preparationId else { throw ViloxError.invalid("IOS_PACKET_DEVICE_PREPARATION_CHANGED") }
  }
  private func handoffToAgent(_ handoff: PacketCaptureHandoff, budget: TimeInterval,
                              settled: @escaping () throws -> [String: Any]?,
                              completion: @escaping (Result<[String: Any], Error>) -> Void) {
    // Intent is durable before the first foreground effect. An HTTP budget
    // can return pending, but never releases the actual XCTest input slot.
    foreground(handoff) { result in
      switch result {
      case .failure(let error): completion(.failure(error))
      case .success(let previous):
        let fd = Darwin.open(self.journal.root.path, O_EVTONLY)
        guard fd >= 0 else { completion(.failure(POSIXError(.EIO))); return }
        let queue = DispatchQueue(label: "dev.vilox.agent.foreground-settlement")
        let source = DispatchSource.makeFileSystemObjectSource(fileDescriptor: fd, eventMask: [.write, .rename], queue: queue)
        var responded = false
        var settling = false
        func deliver(_ result: Result<[String: Any], Error>) {
          guard !responded else { return }; responded = true; completion(result)
        }
        func inspect() {
          guard !settling else { return }
          do {
            guard let value = try settled() else { return }
            settling = true
            // The cancellation handler runs after all original source handlers.
            // Only then may restore release the final control task and publish
            // controlQuiescent; cancel() alone is not a joined watcher.
            source.setCancelHandler {
              Darwin.close(fd)
              self.restore(handoff, previous) { error in
                queue.async {
                  do {
                    if let error { throw error }
                    var final = value
                    if let facts = try self.journal.foregroundFacts(handoff.id) { final["iosForegroundHandoff"] = facts }
                    if let request = handoff.configurationRestoreRequest {
                      try self.journal.updateLease(request.leaseId) { lease in
                        lease.restoreResult = try JSONDecoder().decode(JSONValue.self, from: jsonBytes(final))
                      }
                    }
                    if let request = handoff.routingRequest {
                      final["observationKind"] = "vpn-configuration"; final["requestId"] = request.requestId
                      if let owner = request.owner { final["owner"] = try jsonObject(PacketCapture.bytes(owner)) }
                      _ = try self.journal.routingResult(handoff.id, value: final)
                    }
                    deliver(.success(final))
                  } catch { deliver(.failure(error)) }
                }
              }
            }
            source.cancel()
          } catch {
            // A journal/read failure does not prove the App's effect finished.
            // Keep the original lane and durable handoff unresolved for query.
            deliver(.failure(error))
          }
        }
        source.setCancelHandler { Darwin.close(fd) }
        source.setEventHandler(handler: inspect)
        source.activate()
        queue.async(execute: inspect)
        queue.asyncAfter(deadline: .now() + budget) {
          guard !settling, !responded else { return }
          do {
            if let key = handoff.captureKey {
              if handoff.kind == "source_fence" { deliver(.success(try self.journal.fenceResult(key))) }
              else { deliver(.success(try self.journal.record(key).result(requestId: handoff.requestId, journalOnly: true))) }
            } else if let request = handoff.configurationRestoreRequest {
              deliver(.success(try self.journal.configurationRestoreResult(request)))
            } else { deliver(.failure(ViloxError.invalid("IOS_PACKET_ROUTING_OBSERVATION_UNRESOLVED"))) }
          } catch { deliver(.failure(error)) }
          // The event source remains active. Actual settlement, not this
          // deadline or peer disconnect, later restores the original App.
        }
      }
    }
  }
  private func wait(budget: TimeInterval, settled: @escaping () throws -> [String: Any]?,
                    onTimeout: @escaping () throws -> [String: Any],
                    completion: @escaping (Result<[String: Any], Error>) -> Void) {
    let fd = Darwin.open(journal.root.path, O_EVTONLY)
    guard fd >= 0 else { completion(.failure(POSIXError(.EIO))); return }
    let queue = DispatchQueue(label: "dev.vilox.agent.journal-wait")
    let source = DispatchSource.makeFileSystemObjectSource(fileDescriptor: fd, eventMask: [.write, .rename], queue: queue)
    var finished = false
    func finish(_ result: Result<[String: Any], Error>) {
      guard !finished else { return }; finished = true
      source.cancel(); completion(result)
    }
    func inspect() {
      guard !finished else { return }
      do { if let value = try settled() { finish(.success(value)) } } catch { finish(.failure(error)) }
    }
    source.setCancelHandler { Darwin.close(fd) }
    source.setEventHandler(handler: inspect)
    source.activate()
    queue.async(execute: inspect)
    queue.asyncAfter(deadline: .now() + budget) {
      guard !finished else { return }
      do { finish(.success(try onTimeout())) } catch { finish(.failure(error)) }
    }
  }
}
