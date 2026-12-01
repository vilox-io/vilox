import Foundation
import NetworkExtension

final class PacketTunnelProvider: NEPacketTunnelProvider {
  private enum SettingsState { case notRequested, applying, applied, failed }
  private struct StopMessage: Decodable {
    let kind: String
    let requestId: String
  }

  private let ownerQueue = DispatchQueue(label: "dev.vilox.agent.packet-owner")
  private var state: CaptureState?
  private var record: CaptureState.Record?
  private var carrier: PacketCarrier?
  private var settingsState = SettingsState.notRequested
  private var afterSettingsApplication: (() -> Void)?
  private var stopped = false
  private var stopping = false
  private var finished = false
  private var stopWaiters: [(Error?) -> Void] = []
  private var startCallback: ((Error?) -> Void)?
  private var terminalError: Error?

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
        let state = try CaptureState()
        guard let record = try state.current(), try PacketCapture.ownerKey(record.owner) == key,
              record.planHash == planHash, let token = record.token,
              configuration["profileKind"] as? String == "vilox-test",
              configuration["configurationLeaseId"] as? String == record.plan.configurationLeaseId,
              configuration["configurationId"] as? String == record.plan.sourceIdentity.configurationId,
              configuration["ownerEpoch"] as? String == record.plan.sourceIdentity.ownerEpoch,
              PacketCapture.sha256(Data(token.utf8)) == record.plan.carrierTokenSHA256 else {
          throw ViloxError.invalid("IOS_PACKET_START_NOT_ADMITTED")
        }
        try PacketCapture.validateProvider(record.plan, bundle: Bundle(for: PacketTunnelProvider.self))
        self.state = state
        self.record = record
        let run = UUID().uuidString.lowercased()
        _ = try state.update(owner: record.owner, planHash: record.planHash) { value in
          value.providerRunId = run
          value.state = "starting"
          value.event("provider_started", detail: requestId)
        }
        let transport = try PacketCarrier(plan: record.plan, queue: ownerQueue)
        carrier = transport
        transport.authenticate(owner: record.owner, planHash: planHash, token: token, failure: { [self] error in
          runtimeFailed(error)
        }) { [self] result in
          do {
            try result.get()
            guard !stopped else { return }
            _ = try state.update(owner: record.owner, planHash: record.planHash) { value in
              value.carrierState = "authenticated"
              value.event("carrier_authenticated")
            }
            let settings = NEPacketTunnelNetworkSettings(tunnelRemoteAddress: try PacketCapture.carrierHost(record.plan.carrierAddress))
            settings.mtu = NSNumber(value: record.plan.mtu)
            settings.ipv4Settings = NEIPv4Settings(addresses: [record.plan.ipv4.address], subnetMasks: [record.plan.ipv4.subnetMask])
            settings.ipv6Settings = NEIPv6Settings(addresses: [record.plan.ipv6.address],
              networkPrefixLengths: [NSNumber(value: record.plan.ipv6.prefixLength)])
            let dns = NEDNSSettings(servers: record.plan.dnsServers)
            dns.matchDomains = [""]
            settings.dnsSettings = dns
            settingsState = .applying
            setTunnelNetworkSettings(settings) { [self] error in
              ownerQueue.async {
                self.settingsState = error == nil ? .applied : .failed
                if self.stopped {
                  let callback = self.afterSettingsApplication
                  self.afterSettingsApplication = nil
                  callback?()
                  return
                }
                if let error { self.beginStop(reason: "provider-failed", error: error) { _ in }; return }
                do {
                  _ = try state.update(owner: record.owner, planHash: record.planHash) { value in
                    value.carrierState = "connected"
                    value.packetPumpState = "running"
                    value.state = "active"
                    value.event("packet_pumps_started")
                  }
                  self.readPhonePackets()
                  self.readRemotePackets()
                  let callback = self.startCallback
                  self.startCallback = nil
                  callback?(nil)
                } catch { self.beginStop(reason: "provider-failed", error: error) { _ in } }
              }
            }
          } catch { self.beginStop(reason: "provider-failed", error: error) { _ in } }
        }
      } catch {
        beginStop(reason: "provider-failed", error: error) { _ in }
      }
    }
  }

  override func stopTunnel(with reason: NEProviderStopReason, completionHandler: @escaping () -> Void) {
    ownerQueue.async { [self] in
      beginStop(reason: "user-system-stop", error: nil) { _ in completionHandler() }
    }
  }

  override func handleAppMessage(_ messageData: Data, completionHandler: ((Data?) -> Void)? = nil) {
    ownerQueue.async { [self] in
      do {
        let message = try JSONDecoder().decode(StopMessage.self, from: messageData)
        guard message.kind == "stop", let record else { throw ViloxError.invalid("IOS_PACKET_STOP_MESSAGE_INVALID") }
        beginStop(reason: "requested", error: nil) { stopError in
          guard stopError == nil else {
            completionHandler?(nil)
            return
          }
          let response: [String: Any] = ["requestId": message.requestId, "planHash": record.planHash,
            "packetPumpState": "retired", "carrierState": "closed"]
          completionHandler?(try? jsonBytes(response))
        }
      } catch {
        completionHandler?(nil)
      }
    }
  }

  private func readPhonePackets() {
    dispatchPrecondition(condition: .onQueue(ownerQueue))
    guard !stopped else { return }
    packetFlow.readPackets { [weak self] packets, protocols in
      guard let self else { return }
      self.ownerQueue.async {
        guard !self.stopped else { return }
        guard packets.count == protocols.count else {
          self.beginStop(reason: "provider-failed", error: ViloxError.invalid("IOS_PACKET_FAMILY_COUNT")) { _ in }
          return
        }
        self.sendPhonePackets(packets, protocols: protocols, index: 0)
      }
    }
  }

  private func sendPhonePackets(_ packets: [Data], protocols: [NSNumber], index: Int) {
    guard !stopped else { return }
    guard index < packets.count else {
      readPhonePackets()
      return
    }
    do {
      guard try PacketCapture.family(packets[index]) == protocols[index], let carrier else {
        throw ViloxError.invalid("IOS_PACKET_FAMILY_MISMATCH")
      }
      try carrier.sendPacket(packets[index]) { [weak self] result in
        guard let self else { return }
        self.ownerQueue.async {
          guard !self.stopped else { return }
          switch result {
          case .success: self.sendPhonePackets(packets, protocols: protocols, index: index + 1)
          case .failure(let error): self.runtimeFailed(error)
          }
        }
      }
    } catch { runtimeFailed(error) }
  }

  private func readRemotePackets() {
    guard !stopped, let carrier else { return }
    carrier.receivePacket { [weak self] result in
      guard let self else { return }
      self.ownerQueue.async {
        guard !self.stopped else { return }
        do {
          let packet = try result.get()
          let family = try PacketCapture.family(packet)
          guard self.packetFlow.writePackets([packet], withProtocols: [family]) else {
            throw ViloxError.invalid("IOS_PACKET_OS_WRITE_REJECTED")
          }
          self.readRemotePackets()
        } catch { self.runtimeFailed(error) }
      }
    }
  }

  private func runtimeFailed(_ error: Error) {
    beginStop(reason: settingsState == .applied ? "transport-lost" : "provider-failed", error: error) { _ in }
  }

  private func beginStop(reason: String, error: Error?, completion: @escaping (Error?) -> Void) {
    dispatchPrecondition(condition: .onQueue(ownerQueue))
    if finished {
      completion(terminalError)
      return
    }
    stopWaiters.append(completion)
    if stopping { return }
    stopping = true
    stopped = true
    var stopError = error
    if let state, let record {
      do {
        _ = try state.update(owner: record.owner, planHash: record.planHash) { value in
          value.packetPumpState = "retiring"
          value.carrierState = "closing"
          value.state = "retiring"
          value.stopReason = reason
          if let error { value.error = String(describing: error) }
          value.event(error == nil ? "capture_stopping" : "capture_stop_failed", detail: reason)
        }
      } catch {
        if stopError == nil { stopError = error }
      }
    }
    terminalError = stopError
    let removeSettings: () -> Void = { [self] in
      if settingsState == .notRequested {
        finishStop(nil)
        return
      }
      setTunnelNetworkSettings(nil) { [self] error in
        ownerQueue.async { self.finishStop(error) }
      }
    }
    let afterCarrier: () -> Void = { [self] in
      if settingsState == .applying {
        afterSettingsApplication = removeSettings
      } else {
        removeSettings()
      }
    }
    if let carrier { carrier.close(afterCarrier) } else { afterCarrier() }
  }

  private func finishStop(_ settingsError: Error?) {
    dispatchPrecondition(condition: .onQueue(ownerQueue))
    guard !finished else { return }
    finished = true
    var stopError = terminalError ?? settingsError
    if let state, let record {
      do {
        _ = try state.update(owner: record.owner, planHash: record.planHash) { value in
          value.packetPumpState = "retired"
          value.carrierState = "closed"
          value.state = stopError == nil ? "closed" : "failed"
          value.token = nil
          if let stopError { value.error = String(describing: stopError) }
          value.event(stopError == nil ? "capture_stopped" : "capture_failed",
            detail: value.stopReason)
        }
      } catch {
        if stopError == nil { stopError = error }
      }
    }
    terminalError = stopError
    carrier = nil
    let callback = startCallback
    startCallback = nil
    if let callback {
      callback(stopError ?? ViloxError.invalid("IOS_PACKET_START_CANCELLED"))
    } else if let stopError {
      cancelTunnelWithError(stopError)
    }
    let waiters = stopWaiters
    stopWaiters.removeAll()
    waiters.forEach { $0(stopError) }
  }
}
