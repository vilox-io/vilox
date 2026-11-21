import Foundation
import NetworkExtension

final class PacketTunnelProvider: NEPacketTunnelProvider {
  // This gate belongs to this extension incarnation only. It is never reset,
  // even if an OS callback arrives after Stop or after a different capture.
  private final class GenerationGate { var accepting = true }
  private enum SettingsState { case notRequested, applying, applied, failed }
  private struct StopMessage: Decodable {
    let kind: String
    let requestId: String
    let owner: NativeNetworkCaptureOwner
    let planHash: String
  }
  private let ownerQueue = DispatchQueue(label: "dev.vilox.agent.packet-owner")
  private let gate = GenerationGate()
  private var journal: CaptureJournal?
  private var key: String?
  private var carrier: PacketCarrier?
  private var pendingPacketReadRegistration = false
  private var settingsState = SettingsState.notRequested
  private var afterSettingsApplication: (() -> Void)?
  private var sealed = false
  private var retirementError: Error?
  private var retiring = false
  private var stopWaiters: [(Error?) -> Void] = []
  private var startCallback: ((Error?) -> Void)?

  override func startTunnel(options: [String: NSObject]?, completionHandler: @escaping (Error?) -> Void) {
    ownerQueue.async { [self] in
      startCallback = completionHandler
      do {
        guard #available(iOS 17.4, *) else { throw ViloxError.invalid("IOS_PACKET_REQUIRES_IOS_17_4") }
        guard let options, let key = options["captureKey"] as? String,
              let requestId = options["requestId"] as? String, let planHash = options["planHash"] as? String,
              let configuration = (protocolConfiguration as? NETunnelProviderProtocol)?.providerConfiguration else {
          throw ViloxError.invalid("IOS_PACKET_START_BINDING_INVALID")
        }
        let journal = try CaptureJournal()
        let record = try journal.record(key)
        guard configuration["profileKind"] as? String == "vilox-test",
              configuration["configurationLeaseId"] as? String == record.plan.configurationLeaseId,
              configuration["configurationId"] as? String == record.plan.sourceIdentity.configurationId,
              configuration["ownerEpoch"] as? String == record.plan.sourceIdentity.ownerEpoch,
              let lease = try journal.lease(record.plan.configurationLeaseId), lease.activeCaptureKey == key,
              lease.state == "held", lease.persistentConfigurationObserved,
              lease.authorizationPolicyHash == record.plan.authorizationPolicyHash,
              record.planHash == planHash, let token = record.token,
              record.operations[requestId]?.kind == "start", record.operations[requestId]?.stage == "applying",
              record.permission == "granted", record.providerRunId == nil, !record.generationFenced,
              PacketCapture.sha256(Data(token.utf8)) == record.plan.carrierTokenSHA256 else {
          throw ViloxError.invalid("IOS_PACKET_START_NOT_ADMITTED")
        }
        try PacketCapture.validateProvider(record.plan, bundle: Bundle(for: PacketTunnelProvider.self))
        self.journal = journal; self.key = key
        let run = UUID().uuidString.lowercased()
        try journal.update(key) { value in
          value.providerRunId = run; value.state = "starting"; value.event("provider_started")
        }
        let transport = try PacketCarrier(plan: record.plan, queue: ownerQueue)
        carrier = transport
        transport.authenticate(owner: record.owner, planHash: planHash, token: token, failure: { [self] error in
          beginRetirement(reason: "transport-lost", error: error) { _ in self.cancelTunnelWithError(error) }
        }) { [self] result in
          do {
            try result.get()
            guard gate.accepting else { return }
            try journal.update(key) { value in value.carrierState = "authenticated"; value.event("carrier_authenticated") }
            let settings = NEPacketTunnelNetworkSettings(tunnelRemoteAddress: try PacketCapture.carrierHost(record.plan.carrierAddress))
            settings.mtu = NSNumber(value: record.plan.mtu)
            // includeAllNetworks on NETunnelProviderProtocol owns both default
            // routes. Do not combine it with includedRoutes(.default()).
            settings.ipv4Settings = NEIPv4Settings(addresses: [record.plan.ipv4.address], subnetMasks: [record.plan.ipv4.subnetMask])
            settings.ipv6Settings = NEIPv6Settings(addresses: [record.plan.ipv6.address], networkPrefixLengths: [NSNumber(value: record.plan.ipv6.prefixLength)])
            let dns = NEDNSSettings(servers: record.plan.dnsServers)
            dns.matchDomains = [""]
            settings.dnsSettings = dns
            settingsState = .applying
            setTunnelNetworkSettings(settings) { [self] error in
              ownerQueue.async {
                self.settingsState = error == nil ? .applied : .failed
                guard self.gate.accepting else {
                  let callback = self.afterSettingsApplication; self.afterSettingsApplication = nil; callback?()
                  return
                }
                if let error { self.startFailed(error); return }
                do {
                  try journal.update(key) { value in
                    value.packetPumpState = "running"; value.state = "active"
                    value.operations[requestId]?.stage = "completed"; value.event("packet_pumps_started")
                  }
                  self.readPhonePackets()
                  self.readRemotePackets()
                  let callback = self.startCallback; self.startCallback = nil; callback?(nil)
                } catch { self.startFailed(error) }
              }
            }
          } catch { startFailed(error) }
        }
      } catch { startFailed(error) }
    }
  }

  override func stopTunnel(with reason: NEProviderStopReason, completionHandler: @escaping () -> Void) {
    ownerQueue.async { [self] in
      beginRetirement(reason: retiring ? nil : "user-system-stop", error: nil) { _ in completionHandler() }
    }
  }

  override func handleAppMessage(_ messageData: Data, completionHandler: ((Data?) -> Void)? = nil) {
    ownerQueue.async { [self] in
      do {
        let message = try JSONDecoder().decode(StopMessage.self, from: messageData)
        guard message.kind == "stop", let key, let journal else { throw ViloxError.invalid("IOS_PACKET_STOP_MESSAGE_INVALID") }
        let value = try journal.record(key)
        guard value.planHash == message.planHash, try PacketCapture.same(value.owner, message.owner),
              ["stop", "source_fence"].contains(value.operations[message.requestId]?.kind ?? ""), value.operations[message.requestId]?.stage == "applying" else {
          throw ViloxError.invalid("IOS_PACKET_STOP_OWNER_CHANGED")
        }
        beginRetirement(reason: "requested", error: nil) { _ in
          guard let record = try? journal.record(key) else { completionHandler?(nil); return }
          let response: [String: Any] = ["requestId": message.requestId, "planHash": message.planHash,
            "packetPumpState": record.packetPumpState, "carrierState": record.carrierState]
          completionHandler?(try? jsonBytes(response))
        }
      } catch { completionHandler?(nil) }
    }
  }

  private func readPhonePackets() {
    dispatchPrecondition(condition: .onQueue(ownerQueue))
    guard gate.accepting else { return }
    pendingPacketReadRegistration = true
    let generationGate = gate
    packetFlow.readPackets { [self, generationGate] packets, protocols in
      ownerQueue.async {
        // A waiting SDK registration has no effect permission after the fence.
        // Its late callback must not publish, write, re-read or touch another
        // journal. Only producers admitted on this queue can perform effects.
        guard generationGate.accepting else { return }
        self.pendingPacketReadRegistration = false
        guard packets.count == protocols.count else { self.startFailed(ViloxError.invalid("IOS_PACKET_FAMILY_COUNT")); return }
        self.sendPhonePackets(packets, protocols: protocols, index: 0)
      }
    }
  }
  private func sendPhonePackets(_ packets: [Data], protocols: [NSNumber], index: Int) {
    guard gate.accepting else { return }
    guard index < packets.count else { readPhonePackets(); return }
    do {
      guard try PacketCapture.family(packets[index]) == protocols[index], let carrier else { throw ViloxError.invalid("IOS_PACKET_FAMILY_MISMATCH") }
      try carrier.sendPacket(packets[index]) { [self] result in
        guard gate.accepting else { return }
        switch result {
        case .success: sendPhonePackets(packets, protocols: protocols, index: index + 1)
        case .failure(let error): startFailed(error)
        }
      }
    } catch { startFailed(error) }
  }
  private func readRemotePackets() {
    guard gate.accepting, let carrier else { return }
    carrier.receivePacket { [self] result in
      guard gate.accepting else { return }
      do {
        let packet = try result.get(), family = try PacketCapture.family(packet)
        guard packetFlow.writePackets([packet], withProtocols: [family]) else { throw ViloxError.invalid("IOS_PACKET_OS_WRITE_REJECTED") }
        readRemotePackets()
      } catch { startFailed(error) }
    }
  }
  private func startFailed(_ error: Error) {
    beginRetirement(reason: settingsState == .applied ? "transport-lost" : "provider-failed", error: error) { [self] _ in
      if let callback = startCallback { startCallback = nil; callback(error) }
      else { cancelTunnelWithError(error) }
    }
  }
  private func beginRetirement(reason: String?, error: Error?, completion: @escaping (Error?) -> Void) {
    dispatchPrecondition(condition: .onQueue(ownerQueue))
    if sealed { completion(retirementError); return }
    stopWaiters.append(completion)
    guard !retiring else { return }
    retiring = true
    gate.accepting = false // permanent, before cancellation or any asynchronous work
    var journalError: Error?
    if let key, let journal {
      do {
        try journal.update(key) { value in
          value.packetPumpState = "retiring"; value.state = "retiring"
          if let reason { value.stopReason = reason }
          if error != nil { value.error = "IOS_PACKET_PROVIDER_TERMINATED" }
          value.event("generation_effects_fenced", detail: "pendingSDKReadRegistration=\(pendingPacketReadRegistration); active socket callbacks join before retirement")
        }
      } catch { journalError = error }
    }
    let finish: (Error?) -> Void = { [self] settingsError in
      dispatchPrecondition(condition: .onQueue(ownerQueue))
      var terminalError = settingsError ?? journalError
      if let key, let journal {
        do {
          try journal.update(key) { value in
            // The effect gate is closed, the carrier has joined, and any
            // in-flight settings application has returned. The Agent observes
            // the OS VPN and restores its configuration independently.
            value.carrierState = "closed"; value.packetPumpState = "retired"
            value.state = "unresolved" // App must separately observe OS disconnected and restore config.
            value.token = nil
            if error != nil { value.operations = value.operations.mapValues { operation in
              var operation = operation
              if operation.kind == "start", operation.stage == "applying" { operation.stage = "failed"; operation.error = "IOS_PACKET_PROVIDER_TERMINATED" }
              return operation
            } }
            value.event("packet_producers_retired", detail: "SDKReadRegistrationPending=\(self.pendingPacketReadRegistration); generation effect gate permanently closed")
          }
        } catch { terminalError = error }
      }
      retirementError = terminalError
      sealed = true
      carrier = nil
      if let callback = startCallback {
        startCallback = nil
        callback(error ?? ViloxError.invalid("IOS_PACKET_START_CANCELLED"))
      }
      let waiters = stopWaiters; stopWaiters.removeAll()
      waiters.forEach { $0(terminalError) }
    }
    let removeSettings: () -> Void = { [self] in
      if settingsState == .notRequested {
        finish(nil)
        return
      }
      setTunnelNetworkSettings(nil) { [self] settingsError in
        ownerQueue.async { finish(settingsError) }
      }
    }
    let afterCarrier: () -> Void = { [self] in
      // A pending settings-apply callback is an admitted producer too. Wait
      // for it before removing settings, so no late successful apply can
      // reinstall routes after the generation's retirement.
      if settingsState == .applying { afterSettingsApplication = removeSettings }
      else { removeSettings() }
    }
    if let carrier { carrier.close(afterCarrier) } else { afterCarrier() }
  }
}
