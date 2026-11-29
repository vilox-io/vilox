import Foundation
import Network
import NetworkExtension
import Security
import Darwin
import CryptoKit

private let tcpTerminalContract = "mac_app_proxy_tcp_terminal_v1"

private func captureSHA256(_ data: Data) -> String {
    SHA256.hash(data: data).map { String(format: "%02x", $0) }.joined()
}

private func captureErrorFacts(_ error: Error) -> (domain: String, code: Int64) {
    let value = error as NSError
    return (value.domain, Int64(value.code))
}

private func captureFlowAbortError() -> NSError {
    NSError(domain: NEAppProxyErrorDomain, code: NEAppProxyFlowError.Code.aborted.rawValue)
}

private struct SourceAdmission {
    let id: UUID
    let source: [String: Any]
    let sourceEpoch: UInt64
    let ordinal: UInt64
}

// Carries the actual failing validation stage and API result. A diagnostic
// domain string alone cannot establish a rejected reservation's lifecycle.
private struct SourceIdentityRejection: Error {
    let stage: String
    let nativeError: NSError
    let hasOSStatus: Bool
    init(_ stage: String, _ domain: String, _ code: Int, hasOSStatus: Bool = true) {
        self.stage = stage
        nativeError = NSError(domain: domain, code: code)
        self.hasOSStatus = hasOSStatus
    }
}

private final class SourceCheckpoint {
    let request: CaptureCheckpointRequest
    let cutEpoch: UInt64
    let nextEpoch: UInt64
    let markerOrdinal: UInt64
    let deadline: UInt64
    let historyThrough: UInt64
    var state = "settling"
    var releaseState = "held"
    var revision: UInt64 = 1
    var sources: [UUID: NativeSourceFrontier] = [:]
    var retiredSources: [UUID: TCPRelay] = [:]
    var journalThrough: UInt64 = 0
    var sourceCount: UInt64 = 0
    var gatedSources: Set<UUID> = []
    var heldBytes: UInt64 = 0
    var rosterSHA256 = ""
    var receiptSHA256 = ""
    var hostCommitSHA256 = ""
    var sealSequence: UInt64 = 0
    var failure = ""
    var timer: DispatchSourceTimer?
    var requestedRelease: (CaptureRegistryRequest, (Data?) -> Void)?

    init(_ request: CaptureCheckpointRequest, cutEpoch: UInt64, marker: UInt64, deadline: UInt64, historyThrough: UInt64) {
        self.request = request; self.cutEpoch = cutEpoch; nextEpoch = cutEpoch + 1
        markerOrdinal = marker; self.deadline = deadline; self.historyThrough = historyThrough
    }
    func admittedAfterMarker(_ admission: SourceAdmission) -> Bool {
        admission.sourceEpoch == nextEpoch && admission.ordinal > markerOrdinal && sources[admission.id] == nil
    }
    var facts: [String: Any] {
        ["contract": captureCheckpointContract, "checkpointID": request.checkpointID,
         "checkpointState": state, "releaseState": releaseState, "revision": revision,
         "cutEpoch": cutEpoch, "nextEpoch": nextEpoch, "markerOrdinal": markerOrdinal,
         "sourceCount": sourceCount, "heldBytes": heldBytes, "heldSources": gatedSources.count,
         "deadlineMonotonicNanos": deadline, "rosterSha256": rosterSHA256,
         "producerReceiptSha256": receiptSHA256, "hostCommitReceiptSha256": hostCommitSHA256,
         "sealSequence": sealSequence, "failureReason": failure, "journalThrough": journalThrough]
    }
}

private final class NativeSourceFrontier {
    let admission: SourceAdmission
    let observedOffset: UInt64
    let observedSHA256: String
    let pendingReadID: String
    let pendingReadIssuedEpoch: UInt64
    let precutSendID: String
    var sendCompletedOffset: UInt64
    var sendCompletedSHA256: String
    var hostAssociation: String
    var identityState = "verified"
    var inputPrefixState = "unresolved"
    init(_ admission: SourceAdmission, observed: UInt64, observedSHA256: String, sent: UInt64, sentSHA256: String,
         pendingReadID: String, pendingReadIssuedEpoch: UInt64, sendID: String, hostAssociation: String) {
        self.admission = admission; observedOffset = observed; self.observedSHA256 = observedSHA256
        sendCompletedOffset = sent; sendCompletedSHA256 = sentSHA256; self.pendingReadID = pendingReadID
        self.pendingReadIssuedEpoch = pendingReadIssuedEpoch; precutSendID = sendID; self.hostAssociation = hostAssociation
    }
    func facts(_ checkpoint: SourceCheckpoint, index: Int) -> [String: Any] {
        ["checkpointContract": captureCheckpointContract, "checkpointID": checkpoint.request.checkpointID,
         "cutEpoch": checkpoint.cutEpoch, "rosterIndex": index, "connectionID": admission.source["connectionID"]!,
         "reservationID": admission.id.uuidString, "sourceEpoch": admission.sourceEpoch, "admissionOrdinal": admission.ordinal,
         "identityState": identityState, "hostAssociation": hostAssociation, "inputPrefixState": inputPrefixState,
         "observedOffset": observedOffset, "observedSha256": observedSHA256,
         "sendCompletedOffset": sendCompletedOffset, "sendCompletedSha256": sendCompletedSHA256,
         "pendingReadID": pendingReadID, "pendingReadIssuedEpoch": pendingReadIssuedEpoch,
         "pendingReadDisposition": pendingReadID.isEmpty ? "none" : "pending_read_to_next_observation_epoch",
         "precutSendID": precutSendID]
    }
}

// One fixed TCP diversion, with independent immutable source entries. Only the
// exact selected entry retains a flow; every other flow stays on its OS path.
final class SimulatorCaptureProvider: NETransparentProxyProvider, NEAppProxyUDPFlowHandling {
    private let queue = DispatchQueue(label: "dev.vilox.simulator-capture")
    private let identityQueue = DispatchQueue(label: "dev.vilox.simulator-capture.identity")
    private let admissionLock = NSLock()
    private final class Entry {
        let configuration: CaptureConfiguration
        let executables: [String: [CaptureExecutable]]
        let journal: EventJournal
        var accepting = false // admissionLock only
        var retiring = false // admissionLock only
        var reservations: [UUID: SourceAdmission] = [:] // admitted queue jobs, admissionLock only
        var inputEpoch: UInt64 = 1 // admissionLock only
        var inputOrdinal: UInt64 = 0 // admissionLock only
        var pending: [UUID: PendingFlow] = [:] // queue only below
        var relays: [UUID: TCPRelay] = [:]
        var sequence: UInt64 = 0
        var journalError = ""
        var journalFailure: CaptureJournalFailure?
        var stoppedLoss: CaptureStoppedLossTerminal?
        var state = "active"
        var drained = false
        var terminalPage: [String: Any]?
        var drain: (CaptureRegistryRequest, (Data?) -> Void)?
        var checkpoint: SourceCheckpoint?
        var checkpointIDs: Set<String> = []
        var checkpointBeginning = false
        init(_ configuration: CaptureConfiguration) throws {
            self.configuration = configuration
            executables = Dictionary(grouping: configuration.executableScope!, by: { $0.path })
            journal = try EventJournal()
        }
    }
    private struct PendingFlow {
        let flow: NEAppProxyFlow
        let source: [String: Any]
        let admission: SourceAdmission
        let identityOperationID: String
        var cancelled = false
    }
    private var published: [String: Entry] = [:] // admissionLock only
    private var ingressEndpoints: Set<String> = [] // admissionLock only
    private var stopping = false // admissionLock only
    private var entries: [String: Entry] = [:] // queue only below
    private var removed: [String: Entry] = [:]
    private var registryConfiguration: CaptureRegistryConfiguration?
    private var providerEpoch = ""
    private var revision: UInt64 = 0
    private var registryJournal: CaptureRegistryJournal?
    private var closing = false
    private var settingsPending = false
    private var networkSettingsApplied = false
    private var stopCompletion: (() -> Void)?

    private var registry: CaptureRegistryIdentity {
        CaptureRegistryIdentity(registryID: registryConfiguration?.registryID ?? "", registryEpoch: registryConfiguration?.registryEpoch ?? "",
            providerEpoch: providerEpoch, registryRevision: revision)
    }
    override func startProxy(options: [String: Any]? = nil, completionHandler: @escaping (Error?) -> Void) {
        admissionLock.lock()
        stopping = false
        // Publish start before stop can enqueue. A late settings callback cannot
        // reopen admission; new provider epochs never replay persisted entries.
        queue.async {
            do {
                guard let proto = self.protocolConfiguration as? NETunnelProviderProtocol,
                      let data = proto.providerConfiguration?["captureRegistry"] as? Data else { throw self.failure("REGISTRY_CONFIGURATION_REQUIRED") }
                let configuration = try JSONDecoder().decode(CaptureRegistryConfiguration.self, from: data)
                guard configuration.valid, configuration.hostBoot == (try captureHostBoot()) else { throw self.failure("REGISTRY_CONFIGURATION_CHANGED") }
                self.registryConfiguration = configuration
                self.providerEpoch = UUID().uuidString
                let journal = try CaptureRegistryJournal(self.registry, create: true)
                try journal.start(self.registry)
                self.registryJournal = journal
                self.admissionLock.lock()
                let stopped = self.stopping
                self.admissionLock.unlock()
                guard !stopped else { throw self.failure("PROVIDER_STOPPED_DURING_SETTINGS") }
                self.settingsPending = true
                let settings = NETransparentProxyNetworkSettings(tunnelRemoteAddress: "127.0.0.1")
                settings.includedNetworkRules = [
                    NENetworkRule(remoteNetworkEndpoint: nil, remotePrefix: 0, localNetworkEndpoint: nil, localPrefix: 0, protocol: .TCP, direction: .outbound),
                    NENetworkRule(remoteNetworkEndpoint: .hostPort(host: "127.0.0.0", port: .any), remotePrefix: 8, localNetworkEndpoint: nil, localPrefix: 0, protocol: .TCP, direction: .outbound),
                    NENetworkRule(remoteNetworkEndpoint: .hostPort(host: "::1", port: .any), remotePrefix: 128, localNetworkEndpoint: nil, localPrefix: 0, protocol: .TCP, direction: .outbound)
                ]
                // Exact ingress bypass is in the synchronous source callback.
                // Entry changes never reapply settings or disturb other relays.
                settings.excludedNetworkRules = []
                self.setTunnelNetworkSettings(settings) { error in
                    self.queue.async {
                        self.settingsPending = false
                        self.admissionLock.lock()
                        let stopped = self.stopping
                        self.admissionLock.unlock()
                        self.networkSettingsApplied = error == nil && !stopped
                        completionHandler(error ?? (stopped ? self.failure("PROVIDER_STOPPED_DURING_SETTINGS") : nil))
                        self.completeGlobalStop()
                    }
                }
            } catch { completionHandler(error); self.completeGlobalStop() }
        }
        admissionLock.unlock()
    }
    override func handleNewFlow(_ flow: NEAppProxyFlow) -> Bool {
        guard let tcp = flow as? NEAppProxyTCPFlow else { return false }
        return admit(flow, endpoint: tcp.remoteFlowEndpoint)
    }
    func handleNewUDPFlow(_ flow: NEAppProxyUDPFlow, initialRemoteFlowEndpoint remoteEndpoint: Network.NWEndpoint) -> Bool { false }

    private func admit(_ flow: NEAppProxyFlow, endpoint: Network.NWEndpoint) -> Bool {
        guard let endpointText = applicationEndpoint(endpoint) else { return false }
        admissionLock.lock()
        guard !stopping, !ingressEndpoints.contains(endpointText) else { admissionLock.unlock(); return false }
        let candidates = Array(published.values).filter { $0.accepting }
        admissionLock.unlock()
        guard !candidates.isEmpty, let token = flow.metaData.sourceAppAuditToken,
              let identity = kernelSourceIdentity(token), identity.pid != getpid() else { return false }
        let signingID = flow.metaData.sourceAppSigningIdentifier
        let matches = candidates.compactMap { entry -> (Entry, CaptureExecutable)? in
            guard entry.configuration.allowsEndpoint(endpointText),
                  let executable = entry.executables[identity.path]?.first(where: { candidate in
                candidate.signingID == signingID
            }) else { return nil }
            return (entry, executable)
        }
        guard matches.count == 1, let (entry, executable) = matches.first else { return false }
        let id = UUID()
        let identityOperationID = UUID().uuidString
        var source: [String: Any] = ["sessionID": entry.configuration.sessionID, "captureID": entry.configuration.captureID,
            "generation": entry.configuration.generation, "signingID": signingID, "auditToken": token.base64EncodedString(),
            "pid": identity.pid, "executablePath": identity.path, "applicationEndpoint": endpointText,
            "connectionID": id.uuidString.replacingOccurrences(of: "-", with: "").lowercased(), "captured": true, "transport": "tcp", "targetKind": executable.kind,
            "providerAccepted": true, "identityOperationID": identityOperationID]
        source["simulatorID"] = executable.simulatorID!
        admissionLock.lock()
        guard !stopping, published[entry.configuration.captureID] === entry, entry.accepting,
              !ingressEndpoints.contains(endpointText) else { admissionLock.unlock(); return false }
        entry.inputOrdinal += 1
        let admission = SourceAdmission(id: id, source: source, sourceEpoch: entry.inputEpoch, ordinal: entry.inputOrdinal)
        source["reservationID"] = id.uuidString
        source["sourceEpoch"] = admission.sourceEpoch
        source["admissionOrdinal"] = admission.ordinal
        let frozen = source
        entry.reservations[id] = admission
        queue.async {
            self.admissionLock.lock()
            entry.reservations.removeValue(forKey: id)
            let retired = entry.retiring || self.stopping
            self.admissionLock.unlock()
            if retired {
                let error = self.failure("PROVIDER_DRAINED_BEFORE_IDENTITY_CONFIRMED")
                flow.closeReadWithError(error); flow.closeWriteWithError(error)
                self.record(entry, frozen.merging(["event": "source_not_captured", "captured": false, "reason": error.domain], uniquingKeysWith: { _, new in new }))
                self.completeDrain(entry)
                return
            }
            entry.pending[id] = PendingFlow(flow: flow, source: frozen, admission: admission, identityOperationID: identityOperationID)
            self.record(entry, frozen.merging(["event": "source_reserved"], uniquingKeysWith: { _, new in new }))
            self.gateSource(entry, id: id)
            self.identityQueue.async {
                let result = Result { try validateSourceIdentity(token, executable: executable) }
                self.enqueueIdentity {
                    guard let pending = entry.pending.removeValue(forKey: id) else { return }
                    if pending.cancelled { self.completeDrain(entry); return }
                    self.admissionLock.lock()
                    let retiring = entry.retiring || self.stopping
                    self.admissionLock.unlock()
                    if retiring {
                        let error = self.failure("SOURCE_RETIRED_BEFORE_IDENTITY_CONFIRMED")
                        pending.flow.closeReadWithError(error); pending.flow.closeWriteWithError(error)
                        self.completeDrain(entry)
                        return
                    }
                    switch result {
                    case .failure(let error):
                        let rejection = error as? SourceIdentityRejection
                        let nativeError = rejection?.nativeError ?? (error as NSError)
                        pending.flow.closeReadWithError(nativeError)
                        let closeReadReturned = true
                        pending.flow.closeWriteWithError(nativeError)
                        let closeWriteReturned = true
                        var terminal: [String: Any] = ["event": "source_not_captured", "captured": false, "reason": nativeError.domain]
                        if let rejection, pending.identityOperationID == identityOperationID, entry.relays[id] == nil {
                            // admit has committed to returning true; an async
                            // rejection never returns this flow to OS passthrough.
                            // PendingFlow has never entered TCPRelay.start/open or
                            // issued flow IO. Both close APIs returned, and neither
                            // has a completion callback or an invented OS EOF ACK.
                            terminal.merge([
                                "reservationTerminalContract": "mac_app_proxy_reservation_terminal_v1",
                                "reservationTerminalKind": "identity_rejected_before_selection",
                                "identityOperationID": pending.identityOperationID,
                                "identityStage": rejection.stage, "identityErrorDomain": nativeError.domain,
                                "identityErrorCode": nativeError.code, "identityHasOSStatus": rejection.hasOSStatus,
                                "providerAccepted": true, "identityTaskReturned": true,
                                "closeReadReturned": closeReadReturned, "closeWriteReturned": closeWriteReturned,
                                "selectionIssued": false, "relayCreated": false, "flowOpenIssued": false,
                                "carrierCreated": false, "readIssuedCount": 0, "readObservedCount": 0,
                                "writeIssuedCount": 0, "sendIssuedCount": 0
                            ], uniquingKeysWith: { _, new in new })
                        }
                        self.record(entry, frozen.merging(terminal, uniquingKeysWith: { _, new in new }))
                        if let cut = entry.checkpoint, cut.releaseState == "held", rejection != nil,
                           terminal["reservationTerminalKind"] as? String == "identity_rejected_before_selection",
                           cut.admittedAfterMarker(pending.admission) {
                            // No relay was created and both close calls have returned.
                            // This is the next epoch's terminal reservation, not a
                            // change to a source in the frozen roster.
                            if cut.gatedSources.remove(id) != nil { cut.revision += 1 }
                        } else {
                            self.failCheckpoint(entry, reason: "CHECKPOINT_SOURCE_IDENTITY_FAILED")
                        }
                        self.completeDrain(entry)
                    case .success:
                        let relay = TCPRelay(flow: pending.flow as! NEAppProxyTCPFlow, configuration: entry.configuration,
                            destination: endpointText, connectionID: frozen["connectionID"] as! String, queue: self.queue,
                            admission: pending.admission,
                            readEpoch: { self.currentInputEpoch(entry) },
                            observeRead: { work in self.enqueueReadObservation(entry, work) },
                            holdBytes: { bytes in self.holdCheckpointBytes(entry, bytes: bytes) },
                            checkpointChanged: { self.evaluateCheckpoint(entry) },
                            checkpointFailed: { reason in self.failCheckpoint(entry, reason: reason) },
                            event: { self.record(entry, frozen.merging($0, uniquingKeysWith: { _, new in new })) },
                            closed: {
                                if let checkpoint = entry.checkpoint, checkpoint.releaseState == "held",
                                   checkpoint.gatedSources.contains(id), let relay = entry.relays[id] {
                                    if relay.preservesCheckpointPrefix || relay.nextEpochOpenFailureBeforeInput {
                                        checkpoint.retiredSources[id] = relay
                                    } else {
                                        self.failCheckpoint(entry, reason: "CHECKPOINT_SOURCE_TERMINAL")
                                    }
                                }
                                entry.relays.removeValue(forKey: id)
                                self.evaluateCheckpoint(entry)
                                self.completeDrain(entry)
                            })
                        entry.relays[id] = relay
                        if let checkpoint = entry.checkpoint, checkpoint.releaseState == "held" {
                            relay.gateCheckpoint(checkpoint)
                            if DispatchTime.now().uptimeNanoseconds >= checkpoint.deadline {
                                self.failCheckpoint(entry, reason: "CHECKPOINT_DEADLINE_EXCEEDED")
                            } else if let frontier = checkpoint.sources[id] {
                                // The original identity task has completed. Attach its
                                // same roster frontier before start can issue any input.
                                if relay.settleCheckpointIdentity(checkpoint, frontier: frontier) {
                                    checkpoint.revision += 1
                                } else {
                                    self.failCheckpoint(entry, reason: "CHECKPOINT_SOURCE_IDENTITY_CHANGED")
                                }
                            }
                        }
                        relay.start()
                        self.evaluateCheckpoint(entry)
                    }
                }
            }
        }
        admissionLock.unlock()
        return true
    }
    override func stopProxy(with reason: NEProviderStopReason, completionHandler: @escaping () -> Void) {
        admissionLock.lock()
        stopping = true
        for entry in published.values { entry.accepting = false; entry.retiring = true }
        queue.async {
            for entry in self.entries.values {
                if !entry.drained { self.record(entry, ["event": "provider_stop_requested", "reason": reason.rawValue]) }
                entry.state = "draining"
                self.closeEntry(entry, reason: "PROVIDER_STOPPED")
            }
            self.stopCompletion = completionHandler
            self.completeGlobalStop()
        }
        admissionLock.unlock()
    }

    override func handleAppMessage(_ messageData: Data, completionHandler: ((Data?) -> Void)? = nil) {
        let completion = completionHandler ?? { _ in }
        guard let request = try? JSONDecoder().decode(CaptureRegistryRequest.self, from: messageData) else { completion(nil); return }
        queue.async { self.handle(request, completion) }
    }
    private func handle(_ request: CaptureRegistryRequest, _ completion: @escaping (Data?) -> Void) {
        var admitted = false
        do {
            try request.validate()
            guard registry.sameRegistry(request.registry), networkSettingsApplied else { throw failure("REGISTRY_OWNER_CHANGED") }
            if request.action == "operation-status" {
                guard let journal = registryJournal else { throw failure("REGISTRY_JOURNAL_REQUIRED") }
                let receipt = try journal.read(request.operationID)
                guard let original = receipt["owner"] as? [String: Any], original["captureID"] as? String == request.captureID,
                      original["sessionID"] as? String == request.sessionID, original["generation"] as? String == request.generation,
                      original["configurationHash"] as? String == request.configurationHash else { throw failure("REGISTRY_OPERATION_OWNER_CHANGED") }
                if let result = receipt["result"] as? [String: Any] { reply(result, completion) }
                else { reply(base().merging(["operationID": request.operationID, "operationState": "running"], uniquingKeysWith: { _, new in new }), completion) }
                return
            }
            if request.action == "status" {
                if request.captureID.isEmpty { reply(base(), completion); return }
                let entry = try exactEntry(request, allowRemoved: true)
                reply(try status(entry, request), completion)
                return
            }
            if request.action == "checkpoint-status" {
                let entry = try exactEntry(request, allowRemoved: true)
                guard request.journalID == entry.journal.id else { throw failure("CHECKPOINT_JOURNAL_OWNER_CHANGED") }
                let checkpoint = try exactCheckpoint(entry, request)
                reply(checkpointResult(entry, checkpoint), completion)
                return
            }
            admissionLock.lock()
            let stopped = stopping
            admissionLock.unlock()
            guard !closing, !stopped, let journal = registryJournal else { throw failure("REGISTRY_CLOSING") }
            guard request.bootstrap && revision == 0 && entries.isEmpty || request.registry.providerEpoch == providerEpoch else { throw failure("REGISTRY_PROVIDER_EPOCH_CHANGED") }
            if request.action == "add" || request.action == "remove" || request.action == "shutdown" {
                guard request.registry.registryRevision == revision else { throw failure("REGISTRY_REVISION_CONFLICT") }
            }
            if request.action.hasPrefix("checkpoint-") {
                let entry = try exactEntry(request)
                guard request.journalID == entry.journal.id else { throw failure("CHECKPOINT_JOURNAL_OWNER_CHANGED") }
                guard entry.state == "active", !entry.checkpointBeginning else { throw failure("CHECKPOINT_ENTRY_NOT_ACTIVE") }
                if request.action == "checkpoint-begin" {
                    guard entry.checkpoint?.releaseState != "held", !entry.checkpointIDs.contains(request.checkpoint!.checkpointID) else {
                        throw failure("CHECKPOINT_ALREADY_OWNED")
                    }
                    try journal.admit(request); admitted = true
                    try beginCheckpoint(entry, request, completion)
                    return
                }
                let checkpoint = try exactCheckpoint(entry, request)
                try journal.admit(request); admitted = true
                if request.action == "checkpoint-cancel" {
                    failCheckpoint(entry, reason: "CHECKPOINT_CANCELLED:" + request.checkpoint!.reason!)
                } else {
                    if DispatchTime.now().uptimeNanoseconds >= checkpoint.deadline {
                        failCheckpoint(entry, reason: "CHECKPOINT_DEADLINE_EXCEEDED")
                        guard checkpoint.state == "incomplete", checkpoint.failure == "CHECKPOINT_DEADLINE_EXCEEDED",
                              checkpoint.releaseState == "released", checkpoint.heldBytes == 0,
                              checkpoint.gatedSources.isEmpty, entry.journalError.isEmpty else {
                            throw failure("CHECKPOINT_RELEASE_UNCONFIRMED")
                        }
                        // The original control request has finished handling an
                        // expired gate. It did not accept the requested commit.
                        finish(request, checkpointResult(entry, checkpoint), completion)
                        return
                    }
                    guard checkpoint.releaseState == "held", checkpoint.state == "producer_ready",
                          checkpoint.requestedRelease == nil,
                          let expected = request.checkpoint!.expected, expected.cutEpoch == checkpoint.cutEpoch,
                          expected.rosterSha256 == checkpoint.rosterSHA256, expected.producerReceiptSha256 == checkpoint.receiptSHA256 else {
                        throw failure("CHECKPOINT_RELEASE_PROOF_CHANGED")
                    }
                    checkpoint.requestedRelease = (request, completion)
                    completeCheckpointReleaseIfReady(entry, checkpoint)
                    return
                }
                finish(request, checkpointResult(entry, checkpoint), completion)
                return
            }
            if request.action == "add" {
                let configuration = request.configuration!
                try configuration.validatePreparedScope()
                guard let providerPath = Bundle.main.executableURL?.resolvingSymlinksInPath().path,
                      configuration.executableScope!.allSatisfy({ $0.path != providerPath }) else { throw failure("REGISTRY_CONTROL_PROCESS_CANNOT_BE_CAPTURE_TARGET") }
                if let old = entries[configuration.captureID] {
                    guard old.configuration.sessionID == configuration.sessionID, old.configuration.generation != configuration.generation,
                          old.state == "detached", old.drained, old.journalError.isEmpty, old.journal.committed == old.sequence else { throw failure("REGISTRY_ENTRY_DETACH_REQUIRED") }
                }
                for other in entries.values where other.configuration.captureID != configuration.captureID {
                    guard !overlaps(configuration, other.configuration) else { throw failure("REGISTRY_SOURCE_SCOPE_OVERLAP") }
                }
                let entry = try Entry(configuration)
                try journal.admit(request)
                admitted = true
                if let old = entries[configuration.captureID] {
                    old.terminalPage = try page(old, CaptureRegistryRequest(action: "status", operationID: "", registry: registry, configuration: nil,
                        sessionID: old.configuration.sessionID, captureID: old.configuration.captureID, generation: old.configuration.generation,
                        configurationHash: old.configuration.identity, after: old.sequence, highWatermark: old.sequence, journalID: old.journal.id, bootstrap: false, checkpoint: nil))
                    removed[old.configuration.captureID + ":" + old.configuration.generation] = old
                }
                entries[configuration.captureID] = entry
                admissionLock.lock()
                guard !stopping else { admissionLock.unlock(); throw failure("REGISTRY_PROVIDER_STOPPED_DURING_ADD") }
                entry.accepting = true
                published[configuration.captureID] = entry
                rebuildIngress()
                admissionLock.unlock()
                revision += 1
                record(entry, ["event": "source_started"])
                finish(request, try status(entry, request), completion)
            } else if request.action == "shutdown" {
                guard entries.isEmpty else { throw failure("REGISTRY_ENTRIES_STILL_OWNED") }
                try journal.admit(request)
                admitted = true
                closing = true
                revision += 1
                finish(request, base().merging(["shutdownReady": true], uniquingKeysWith: { _, new in new }), completion)
            } else {
                let entry = try exactEntry(request)
                if request.action == "remove", let accepted = request.lossRetirement {
                    guard let frozen = entry.stoppedLoss, accepted == frozen,
                          entry.state == "detached", entry.drained, entry.pending.isEmpty, entry.relays.isEmpty, reservations(entry) == 0,
                          request.journalID == frozen.journalID, request.after <= frozen.deliveredThrough,
                          request.highWatermark >= request.after, request.highWatermark <= frozen.sequence else { throw failure("SOURCE_LOSS_RETIREMENT_CHANGED") }
                    // Re-read the independently fsynced stop receipt. An in-memory
                    // failure snapshot or an unconfirmed stop cannot admit removal.
                    let original = try journal.read(frozen.stopOperationID)
                    guard original["operationState"] as? String == "completed",
                          let result = original["result"] as? [String: Any],
                          result["operationID"] as? String == frozen.stopOperationID,
                          result["operationAction"] as? String == "stop",
                          let terminal = result["stoppedLossTerminal"],
                          try JSONDecoder().decode(CaptureStoppedLossTerminal.self, from: JSONSerialization.data(withJSONObject: terminal)) == frozen else {
                        throw failure("SOURCE_LOSS_STOP_RECEIPT_UNCONFIRMED")
                    }
                    try journal.admit(request); admitted = true
                    entry.state = "removed"
                    entries.removeValue(forKey: request.captureID)
                    removed[request.captureID + ":" + request.generation] = entry
                    admissionLock.lock()
                    published.removeValue(forKey: request.captureID)
                    rebuildIngress()
                    admissionLock.unlock()
                    revision += 1
                    finish(request, try status(entry, request), completion)
                    return
                }
                if request.action == "remove" {
                    guard entry.stoppedLoss == nil,
                          entry.state == "detached", entry.drained, entry.pending.isEmpty, entry.relays.isEmpty, reservations(entry) == 0,
                          request.journalID == entry.journal.id, request.after == entry.sequence, request.highWatermark == entry.sequence else { throw failure("REGISTRY_ENTRY_DRAIN_UNCOMMITTED") }
                    let _ = try page(entry, request)
                    guard entry.journalError.isEmpty && entry.journal.committed == entry.sequence else { throw failure("REGISTRY_ENTRY_DRAIN_UNCOMMITTED") }
                    try journal.admit(request)
                    admitted = true
                    entry.state = "removed"
                    entries.removeValue(forKey: request.captureID)
                    removed[request.captureID + ":" + request.generation] = entry
                    admissionLock.lock()
                    published.removeValue(forKey: request.captureID)
                    rebuildIngress()
                    admissionLock.unlock()
                    revision += 1
                    entry.terminalPage = try page(entry, request)
                    finish(request, try status(entry, request), completion)
                } else {
                    guard request.action == "drain" || request.action == "stop", entry.drain == nil else { throw failure("REGISTRY_ENTRY_OPERATION_PENDING") }
                    try journal.admit(request)
                    admitted = true
                    if request.action == "stop", entry.journalFailure != nil {
                        try freezeStoppedLoss(entry, request)
                        finish(request, try status(entry, request), completion)
                        return
                    }
                    if entry.drained { finish(request, try status(entry, request), completion); return }
                    admissionLock.lock()
                    entry.accepting = false; entry.retiring = true
                    admissionLock.unlock()
                    entry.state = "draining"
                    entry.drain = (request, completion)
                    record(entry, ["event": "source_drain_requested"])
                    closeEntry(entry, reason: "PROVIDER_DRAINED_BEFORE_IDENTITY_CONFIRMED")
                }
            }
        } catch {
            var result = base().merging(["operationID": request.operationID, "operationAction": request.action,
                "operationState": admitted ? "unknown" : "failed", "errorCode": (error as NSError).domain], uniquingKeysWith: { _, new in new })
            if !admitted, !request.readOnly, registry.sameRegistry(request.registry), let journal = registryJournal {
                do { try journal.admit(request); try journal.finish(request, result) }
                catch {
                    // An existing operation is never overwritten or replayed.
                    result["operationState"] = "unknown"
                    result["errorCode"] = "REGISTRY_REJECTION_RECEIPT_UNCONFIRMED"
                }
            }
            reply(result, completion)
        }
    }
    private func exactEntry(_ request: CaptureRegistryRequest, allowRemoved: Bool = false) throws -> Entry {
        guard request.registry.providerEpoch == providerEpoch,
              let entry = (entries[request.captureID].flatMap { $0.configuration.generation == request.generation ? $0 : nil }) ?? (allowRemoved ? removed[request.captureID + ":" + request.generation] : nil),
              entry.configuration.sessionID == request.sessionID, entry.configuration.generation == request.generation,
              entry.configuration.identity == request.configurationHash else { throw failure("REGISTRY_ENTRY_OWNER_CHANGED") }
        return entry
    }
    private func overlaps(_ a: CaptureConfiguration, _ b: CaptureConfiguration) -> Bool {
        a.executableScope!.contains { x in b.executableScope!.contains { y in
            x.path == y.path && x.signingID == y.signingID
        } }
    }
    // Called under admissionLock. All leased entries, including detached ones,
    // keep their exact ingress destination outside capture until removal.
    private func rebuildIngress() {
        ingressEndpoints = Set(published.values.map { entry in
            let c = entry.configuration
            return c.proxyHost == "::1" ? "[::1]:\(c.proxyPort)" : "127.0.0.1:\(c.proxyPort)"
        })
    }
    private func base() -> [String: Any] {
        ["buildIdentity": buildIdentity, "registry": (try? JSONSerialization.jsonObject(with: captureEncode(registry))) ?? [:],
         "installedConfiguration": true, "routingMethod": "transparent", "sourceScopeVerified": true,
         "networkSettingsApplied": networkSettingsApplied, "entryCount": entries.count]
    }
    private func status(_ entry: Entry, _ request: CaptureRegistryRequest) throws -> [String: Any] {
        if let terminal = entry.stoppedLoss {
            return base().merging(["entryPresent": entry.state != "removed", "entryState": entry.state,
                "removed": entry.state == "removed", "configurationHash": entry.configuration.identity,
                "configuration": entry.configuration.publicFacts,
                "stoppedLossTerminal": try JSONSerialization.jsonObject(with: captureEncode(terminal))], uniquingKeysWith: { _, new in new })
        }
        let provider = try page(entry, request)
        var result = base().merging(["entryPresent": entry.state != "removed", "entryState": entry.state,
            "configurationHash": entry.configuration.identity, "configuration": entry.configuration.publicFacts, "provider": provider], uniquingKeysWith: { _, new in new })
        if entry.state == "removed" { result["removed"] = true; result["entryTerminal"] = provider }
        return result
    }
    private func page(_ entry: Entry, _ request: CaptureRegistryRequest) throws -> [String: Any] {
        if let terminal = entry.terminalPage {
            guard request.after == entry.sequence, request.highWatermark == 0 || request.highWatermark == entry.sequence,
                  request.journalID == entry.journal.id else { throw failure("SOURCE_TERMINAL_CURSOR_REQUIRED") }
            return terminal
        }
        guard request.journalID.isEmpty || request.journalID == entry.journal.id else { throw failure("SOURCE_JOURNAL_OWNER_CHANGED") }
        let high = request.highWatermark == 0 ? entry.sequence : request.highWatermark
        guard high <= entry.sequence else { throw failure("SOURCE_JOURNAL_HIGH_WATERMARK_INVALID") }
        var events: [[String: Any]] = []
        if entry.journalFailure == nil {
            do { try entry.journal.acknowledge(request.after); events = try entry.journal.page(after: request.after, high: high) }
            catch { latchJournalFailure(entry, error: error, operation: "page") }
        }
        let through = (events.last?["sequence"] as? NSNumber)?.uint64Value ?? request.after
        var result: [String: Any] = ["buildIdentity": buildIdentity, "registry": (try? JSONSerialization.jsonObject(with: captureEncode(registry))) ?? [:],
            "sessionID": entry.configuration.sessionID, "captureID": entry.configuration.captureID, "generation": entry.configuration.generation,
            "configurationHash": entry.configuration.identity, "entryState": entry.state,
            "journalID": entry.journal.id, "activeFlows": entry.relays.count + entry.pending.count + reservations(entry), "sequence": entry.sequence,
            "after": request.after, "highWatermark": high, "through": through, "committedAfter": entry.journal.committed,
            "more": through < high, "draining": entry.state == "draining", "drained": entry.drained,
            "callbacksJoined": entry.pending.isEmpty && entry.relays.isEmpty && reservations(entry) == 0,
            "eventsLost": !entry.journalError.isEmpty, "journalError": entry.journalError, "events": events,
            "routingMethod": "transparent", "networkSettingsApplied": networkSettingsApplied, "udpCaptured": false]
        if let failure = entry.journalFailure { result["journalFailure"] = try JSONSerialization.jsonObject(with: captureEncode(failure)) }
        return result
    }
    private func freezeStoppedLoss(_ entry: Entry, _ request: CaptureRegistryRequest) throws {
        guard request.action == "stop", entry.stoppedLoss == nil, let failure = entry.journalFailure,
              entry.state == "detached", entry.drained, entry.pending.isEmpty, entry.relays.isEmpty, reservations(entry) == 0 else {
            throw self.failure("SOURCE_LOSS_STOP_UNCONFIRMED")
        }
        admissionLock.lock()
        let fenced = !entry.accepting && entry.retiring
        admissionLock.unlock()
        guard fenced else { throw self.failure("SOURCE_LOSS_ADMISSION_UNCONFIRMED") }
        // No ACK, repair or deletion: surviving segments remain exactly as they
        // were at the first failure, including a possible partial final write.
        try entry.journal.closePreserving()
        entry.stoppedLoss = CaptureStoppedLossTerminal(contract: "mac_app_proxy_stopped_loss_v1",
            stopOperationID: request.operationID, registry: registry, sessionID: entry.configuration.sessionID,
            captureID: entry.configuration.captureID, generation: entry.configuration.generation,
            configurationHash: entry.configuration.identity, buildIdentity: buildIdentity, journalID: entry.journal.id,
            failure: failure, sequence: entry.sequence, appendedThrough: entry.journal.appendedThrough,
            committedAfter: entry.journal.committed, deliveredThrough: entry.journal.delivered,
            drained: entry.drained, callbacksJoined: true, activeFlows: 0, admissionFenced: fenced,
            journalWriterClosed: true, journalRetained: true)
    }
    private func finish(_ request: CaptureRegistryRequest, _ result: [String: Any], _ completion: @escaping (Data?) -> Void) {
        let value = result.merging(["operationID": request.operationID, "operationAction": request.action, "operationState": "completed"], uniquingKeysWith: { _, new in new })
        do {
            try registryJournal!.finish(request, value)
            if let entry = removed[request.captureID + ":" + request.generation], entry.stoppedLoss == nil, entry.journal.committed == entry.sequence {
                do { try entry.journal.closeAndRemove() } catch { NSLog("Vilox committed source journal cleanup failed %@", error as NSError) }
            }
            reply(value, completion)
        }
        catch { reply(base().merging(["operationID": request.operationID, "operationState": "unknown", "errorCode": "REGISTRY_TERMINAL_RECEIPT_UNCONFIRMED"], uniquingKeysWith: { _, new in new }), completion) }
    }
    private func reply(_ value: [String: Any], _ completion: (Data?) -> Void) { completion(try? JSONSerialization.data(withJSONObject: value, options: [.sortedKeys])) }
    private func closeEntry(_ entry: Entry, reason: String) {
        failCheckpoint(entry, reason: "CHECKPOINT_SOURCE_DRAINED")
        for id in Array(entry.pending.keys) {
            guard var pending = entry.pending[id], !pending.cancelled else { continue }
            pending.cancelled = true; entry.pending[id] = pending
            let error = captureFlowAbortError()
            pending.flow.closeReadWithError(error); pending.flow.closeWriteWithError(error)
            record(entry, pending.source.merging(["event": "source_not_captured", "captured": false, "reason": reason], uniquingKeysWith: { _, new in new }))
        }
        for relay in Array(entry.relays.values) { relay.abortForDrain(reason) }
        completeDrain(entry)
    }
    private func completeDrain(_ entry: Entry) {
        guard entry.state == "draining", entry.pending.isEmpty, entry.relays.isEmpty, reservations(entry) == 0 else { completeGlobalStop(); return }
        if !entry.drained { record(entry, ["event": "source_drained", "callbacksJoined": true]); entry.drained = true }
        entry.state = "detached"
        if let (request, completion) = entry.drain {
            entry.drain = nil
            do { finish(request, try status(entry, request), completion) }
            catch { reply(base().merging(["operationState": "unknown", "errorCode": "SOURCE_DRAIN_RECEIPT_UNCONFIRMED"], uniquingKeysWith: { _, new in new }), completion) }
        }
        completeGlobalStop()
    }
    private func reservations(_ entry: Entry) -> Int {
        admissionLock.lock()
        defer { admissionLock.unlock() }
        return entry.reservations.count
    }
    private func completeGlobalStop() {
        guard let completion = stopCompletion, !settingsPending, entries.values.allSatisfy({ $0.pending.isEmpty && $0.relays.isEmpty && reservations($0) == 0 }) else { return }
        stopCompletion = nil
        networkSettingsApplied = false
        completion()
    }
    private func record(_ entry: Entry, _ data: [String: Any]) {
        // The failed attempt remains a gap. Later cleanup callbacks cannot turn
        // a sticky failure into an ever-growing fictitious journal watermark.
        guard entry.journalFailure == nil else { return }
        entry.sequence += 1
        let identity: [String: Any] = ["sequence": entry.sequence, "time": Date().timeIntervalSince1970,
            "sessionID": entry.configuration.sessionID, "captureID": entry.configuration.captureID, "generation": entry.configuration.generation, "journalID": entry.journal.id,
            "registryID": registry.registryID, "registryEpoch": registry.registryEpoch, "providerEpoch": registry.providerEpoch,
            "configurationHash": entry.configuration.identity, "buildIdentity": buildIdentity, "tcpTerminalContract": tcpTerminalContract,
            "checkpointContract": captureCheckpointContract]
        do { try entry.journal.append(data.merging(identity, uniquingKeysWith: { _, new in new }), sequence: entry.sequence) }
        catch { latchJournalFailure(entry, error: error, operation: "append") }
    }

    private func latchJournalFailure(_ entry: Entry, error: Error, operation: String) {
        guard entry.journalFailure == nil else { return }
        let original = error as NSError
        entry.journalError = original.domain
        entry.journalFailure = CaptureJournalFailure(contract: "mac_app_proxy_journal_failure_v1", operation: operation,
            errorDomain: original.domain, errorCode: original.code, observedSequence: entry.sequence,
            appendedThrough: entry.journal.appendedThrough, committedAfter: entry.journal.committed,
            deliveredThrough: entry.journal.delivered)
        admissionLock.lock()
        entry.accepting = false; entry.retiring = true
        admissionLock.unlock()
        if let checkpoint = entry.checkpoint, checkpoint.releaseState == "held" {
            checkpoint.state = "incomplete"; checkpoint.failure = "CHECKPOINT_JOURNAL_UNCONFIRMED"; checkpoint.revision += 1
        }
        // A failure can occur inside a relay transition. Fence admission now,
        // then let its original pump own the close and callback joins next turn.
        queue.async {
            self.failCheckpoint(entry, reason: "CHECKPOINT_JOURNAL_UNCONFIRMED")
            if entry.state == "active" { entry.state = "draining" }
            self.closeEntry(entry, reason: "SOURCE_JOURNAL_FAILED")
        }
    }

    private func currentInputEpoch(_ entry: Entry) -> UInt64 {
        admissionLock.lock(); defer { admissionLock.unlock() }
        return entry.inputEpoch
    }

    private func enqueueReadObservation(_ entry: Entry, _ work: @escaping (UInt64, UInt64) -> Void) {
        admissionLock.lock()
        entry.inputOrdinal += 1
        let ordinal = entry.inputOrdinal, epoch = entry.inputEpoch
        queue.async { work(epoch, ordinal) }
        admissionLock.unlock()
    }

    private func enqueueIdentity(_ work: @escaping () -> Void) {
        admissionLock.lock(); queue.async(execute: work); admissionLock.unlock()
    }

    private func exactCheckpoint(_ entry: Entry, _ request: CaptureRegistryRequest) throws -> SourceCheckpoint {
        guard let checkpoint = entry.checkpoint, checkpoint.request.checkpointID == request.checkpoint!.checkpointID else {
            throw failure("CHECKPOINT_OWNER_CHANGED")
        }
        return checkpoint
    }

    private func checkpointResult(_ entry: Entry, _ checkpoint: SourceCheckpoint) -> [String: Any] {
        var facts = checkpoint.facts
        facts["journalThrough"] = entry.sequence
        if checkpoint.releaseState == "held", DispatchTime.now().uptimeNanoseconds >= checkpoint.deadline {
            // A status read cannot mutate the gate. It can still report that
            // an expired proof is incomplete before the timer's queue turn.
            facts["checkpointState"] = "incomplete"; facts["failureReason"] = "CHECKPOINT_DEADLINE_EXCEEDED"
        }
        return base().merging(["checkpoint": facts, "configurationHash": entry.configuration.identity,
            "configuration": entry.configuration.publicFacts, "entryState": entry.state,
            "entryPresent": entry.state != "removed"], uniquingKeysWith: { _, new in new })
    }

    private func beginCheckpoint(_ entry: Entry, _ request: CaptureRegistryRequest, _ completion: @escaping (Data?) -> Void) throws {
        let checkpointRequest = request.checkpoint!, now = DispatchTime.now().uptimeNanoseconds
        let (deadline, overflow) = now.addingReportingOverflow(checkpointRequest.budgets!.durationNanos)
        guard !overflow, deadline > now, entry.journalError.isEmpty else { throw failure("CHECKPOINT_BUDGET_OR_JOURNAL_INVALID") }
        entry.checkpointBeginning = true
        entry.checkpointIDs.insert(checkpointRequest.checkpointID)
        admissionLock.lock()
        guard entry.inputEpoch < UInt64.max, entry.inputOrdinal < UInt64.max else {
            admissionLock.unlock(); entry.checkpointBeginning = false; throw failure("CHECKPOINT_EPOCH_EXHAUSTED")
        }
        let cut = entry.inputEpoch
        entry.inputEpoch += 1; entry.inputOrdinal += 1
        let marker = entry.inputOrdinal
        queue.async {
            entry.checkpointBeginning = false
            let checkpoint = SourceCheckpoint(checkpointRequest, cutEpoch: cut, marker: marker, deadline: deadline, historyThrough: entry.sequence)
            entry.checkpoint = checkpoint
            checkpoint.sourceCount = UInt64(entry.pending.count + entry.relays.count)
            self.record(entry, ["event": "checkpoint_started", "checkpointContract": captureCheckpointContract,
                "checkpointID": checkpointRequest.checkpointID, "cutEpoch": cut, "nextEpoch": cut + 1,
                "markerOrdinal": marker, "journalHistoryThrough": checkpoint.historyThrough,
                "deadlineMonotonicNanos": deadline, "budgets": ["heldBytes": checkpointRequest.budgets!.heldBytes,
                    "sources": checkpointRequest.budgets!.sources, "durationNanos": checkpointRequest.budgets!.durationNanos]])
            if entry.state != "active" {
                self.failCheckpoint(entry, reason: "CHECKPOINT_ENTRY_NOT_ACTIVE")
            } else if checkpoint.sourceCount > checkpointRequest.budgets!.sources {
                self.failCheckpoint(entry, reason: "CHECKPOINT_SOURCE_CAPACITY_EXCEEDED")
            } else if checkpoint.releaseState == "held" {
                for (id, pending) in entry.pending {
                    let empty = captureSHA256(Data())
                    let source = NativeSourceFrontier(pending.admission, observed: 0, observedSHA256: empty, sent: 0, sentSHA256: empty,
                        pendingReadID: "", pendingReadIssuedEpoch: 0, sendID: "", hostAssociation: "pending")
                    source.identityState = "pending"
                    checkpoint.sources[id] = source; checkpoint.gatedSources.insert(id)
                }
                for (id, relay) in entry.relays {
                    checkpoint.sources[id] = relay.freezeCheckpoint(checkpoint)
                    checkpoint.gatedSources.insert(id)
                }
                // Preserve unresolved roster entries as native facts too. The
                // later checkpoint_source records contain settled C for seal.
                let roster = checkpoint.sources.values.sorted { $0.admission.ordinal < $1.admission.ordinal }
                for (index, source) in roster.enumerated() {
                    guard DispatchTime.now().uptimeNanoseconds < deadline else { self.failCheckpoint(entry, reason: "CHECKPOINT_DEADLINE_EXCEEDED"); break }
                    self.record(entry, source.facts(checkpoint, index: index).merging(["event": "checkpoint_roster_source"], uniquingKeysWith: { _, new in new }))
                    if !entry.journalError.isEmpty { self.failCheckpoint(entry, reason: "CHECKPOINT_JOURNAL_UNCONFIRMED"); break }
                }
                if checkpoint.releaseState == "held" {
                    let timer = DispatchSource.makeTimerSource(queue: self.queue)
                    checkpoint.timer = timer
                    timer.schedule(deadline: DispatchTime(uptimeNanoseconds: deadline))
                    timer.setEventHandler { [weak provider = self, weak checkpoint] in
                        guard let provider, let checkpoint, entry.checkpoint === checkpoint, checkpoint.releaseState == "held" else { return }
                        provider.failCheckpoint(entry, reason: "CHECKPOINT_DEADLINE_EXCEEDED")
                    }
                    timer.resume()
                    self.evaluateCheckpoint(entry)
                }
            }
            self.finish(request, self.checkpointResult(entry, checkpoint), completion)
        }
        admissionLock.unlock()
    }

    private func gateSource(_ entry: Entry, id: UUID) {
        guard let checkpoint = entry.checkpoint, checkpoint.releaseState == "held" else { return }
        if DispatchTime.now().uptimeNanoseconds >= checkpoint.deadline {
            failCheckpoint(entry, reason: "CHECKPOINT_DEADLINE_EXCEEDED"); return
        }
        checkpoint.gatedSources.insert(id); checkpoint.revision += 1
        if UInt64(checkpoint.gatedSources.count) > checkpoint.request.budgets!.sources {
            failCheckpoint(entry, reason: "CHECKPOINT_SOURCE_CAPACITY_EXCEEDED")
        }
    }

    private func holdCheckpointBytes(_ entry: Entry, bytes: UInt64) -> Bool {
        guard let checkpoint = entry.checkpoint, checkpoint.releaseState == "held" else { return false }
        guard entry.journalError.isEmpty else { failCheckpoint(entry, reason: "CHECKPOINT_JOURNAL_UNCONFIRMED"); return false }
        guard DispatchTime.now().uptimeNanoseconds < checkpoint.deadline else {
            failCheckpoint(entry, reason: "CHECKPOINT_DEADLINE_EXCEEDED"); return false
        }
        let (total, overflow) = checkpoint.heldBytes.addingReportingOverflow(bytes)
        guard !overflow, total <= checkpoint.request.budgets!.heldBytes else {
            failCheckpoint(entry, reason: "CHECKPOINT_HOLD_CAPACITY_EXCEEDED"); return false
        }
        checkpoint.heldBytes = total; checkpoint.revision += 1
        return true
    }

    private func evaluateCheckpoint(_ entry: Entry) {
        guard let checkpoint = entry.checkpoint, checkpoint.releaseState == "held" else { return }
        if checkpoint.state == "producer_ready" {
            completeCheckpointReleaseIfReady(entry, checkpoint)
            return
        }
        guard checkpoint.state == "settling" else { return }
        guard entry.journalError.isEmpty else { failCheckpoint(entry, reason: "CHECKPOINT_JOURNAL_UNCONFIRMED"); return }
        guard DispatchTime.now().uptimeNanoseconds < checkpoint.deadline else { failCheckpoint(entry, reason: "CHECKPOINT_DEADLINE_EXCEEDED"); return }
        for (id, source) in checkpoint.sources {
            if source.identityState == "pending" {
                guard let pending = entry.pending[id], !pending.cancelled,
                      pending.admission.id == source.admission.id,
                      pending.admission.sourceEpoch == source.admission.sourceEpoch,
                      pending.admission.ordinal == source.admission.ordinal else {
                    failCheckpoint(entry, reason: "CHECKPOINT_SOURCE_IDENTITY_CHANGED"); return
                }
                return // The original identity task still owns this exact source.
            }
            guard source.identityState == "verified", let relay = entry.relays[id] ?? checkpoint.retiredSources[id] else { failCheckpoint(entry, reason: "CHECKPOINT_SOURCE_IDENTITY_CHANGED"); return }
            relay.updateCheckpoint(source)
            if relay.finished {
                // A relay can close after finishing the request side while
                // another source still settles. Wait for its joined close
                // record before sealing the roster.
                guard relay.preservesCheckpointPrefix else { failCheckpoint(entry, reason: "CHECKPOINT_SOURCE_TERMINAL"); return }
                guard relay.retired else { return }
                continue
            }
            if source.hostAssociation != "connected" {
                // The real selected source remains in the roster. With no
                // issued input operation its held application prefix is empty;
                // opening the flow does not establish a carrier or consume it.
                if relay.hasUnissuedCheckpointInput || relay.hasPendingFirstReadCheckpointInput { continue }
                if relay.connection == nil { failCheckpoint(entry, reason: "CHECKPOINT_NO_CARRIER_ASSOCIATION") }
                return
            }
            if source.sendCompletedOffset < source.observedOffset { return }
            guard source.sendCompletedOffset == source.observedOffset, source.sendCompletedSHA256 == source.observedSHA256 else {
                failCheckpoint(entry, reason: "CHECKPOINT_SOURCE_PREFIX_MISMATCH"); return
            }
            if relay.hasPendingClientSend { return }
        }
        do {
            let ordered = checkpoint.sources.values.sorted { $0.admission.ordinal < $1.admission.ordinal }
            let roster = ordered.enumerated().map { $0.element.facts(checkpoint, index: $0.offset) }
            checkpoint.rosterSHA256 = captureDigest(try JSONSerialization.data(withJSONObject: roster, options: [.sortedKeys, .withoutEscapingSlashes]))
            for source in roster {
                guard DispatchTime.now().uptimeNanoseconds < checkpoint.deadline else { failCheckpoint(entry, reason: "CHECKPOINT_DEADLINE_EXCEEDED"); return }
                record(entry, source.merging(["event": "checkpoint_source"], uniquingKeysWith: { _, new in new }))
                guard entry.journalError.isEmpty else { failCheckpoint(entry, reason: "CHECKPOINT_JOURNAL_UNCONFIRMED"); return }
            }
            let body: [String: Any] = ["checkpointContract": captureCheckpointContract, "checkpointID": checkpoint.request.checkpointID,
                "cutEpoch": checkpoint.cutEpoch, "nextEpoch": checkpoint.nextEpoch, "markerOrdinal": checkpoint.markerOrdinal,
                "rosterSha256": checkpoint.rosterSHA256, "sourceCount": checkpoint.sourceCount,
                "journalHistoryThrough": checkpoint.historyThrough, "deadlineMonotonicNanos": checkpoint.deadline]
            checkpoint.receiptSHA256 = captureDigest(try JSONSerialization.data(withJSONObject: body, options: [.sortedKeys, .withoutEscapingSlashes]))
            guard DispatchTime.now().uptimeNanoseconds < checkpoint.deadline else { failCheckpoint(entry, reason: "CHECKPOINT_DEADLINE_EXCEEDED"); return }
            checkpoint.sealSequence = entry.sequence + 1
            record(entry, body.merging(["event": "checkpoint_sealed", "producerReceiptSha256": checkpoint.receiptSHA256], uniquingKeysWith: { _, new in new }))
            guard entry.journalError.isEmpty else { failCheckpoint(entry, reason: "CHECKPOINT_JOURNAL_UNCONFIRMED"); return }
            guard DispatchTime.now().uptimeNanoseconds < checkpoint.deadline else { failCheckpoint(entry, reason: "CHECKPOINT_DEADLINE_EXCEEDED"); return }
            checkpoint.state = "producer_ready"; checkpoint.revision += 1
        } catch { failCheckpoint(entry, reason: "CHECKPOINT_SEAL_ENCODING_FAILED") }
    }

    private func completeCheckpointReleaseIfReady(_ entry: Entry, _ checkpoint: SourceCheckpoint) {
        guard let (request, _) = checkpoint.requestedRelease, checkpoint.releaseState == "held" else { return }
        guard entry.journalError.isEmpty else { failCheckpoint(entry, reason: "CHECKPOINT_JOURNAL_UNCONFIRMED"); return }
        guard DispatchTime.now().uptimeNanoseconds < checkpoint.deadline else { failCheckpoint(entry, reason: "CHECKPOINT_DEADLINE_EXCEEDED"); return }
        // This control operation joins the original relay retirement on the
        // provider queue. The existing cut deadline still bounds the wait.
        guard !checkpoint.gatedSources.contains(where: { entry.relays[$0]?.awaitingResponseFailureRetirement == true }) else { return }
        checkpoint.hostCommitSHA256 = request.checkpoint!.hostCommitReceiptSha256!
        releaseCheckpoint(entry, checkpoint)
    }

    private func failCheckpoint(_ entry: Entry, reason: String) {
        guard let checkpoint = entry.checkpoint, checkpoint.releaseState == "held" else { return }
        checkpoint.state = "incomplete"; checkpoint.failure = reason; checkpoint.revision += 1
        releaseCheckpoint(entry, checkpoint)
    }

    private func releaseCheckpoint(_ entry: Entry, _ checkpoint: SourceCheckpoint) {
        guard checkpoint.releaseState == "held" else { return }
        // Revoke the gate before handing any envelope back to its normal pump.
        checkpoint.releaseState = "released"; checkpoint.timer?.cancel(); checkpoint.timer = nil
        var unresolved = false
        var releases: [[String: Any]] = []
        var releasedResponseFailures: [TCPRelay] = []
        for id in checkpoint.gatedSources {
            var facts: [String: Any]
            if let relay = entry.relays[id] ?? checkpoint.retiredSources[id] {
                facts = relay.releaseCheckpoint(checkpoint.request.checkpointID)
                if relay.hasCheckpointResponseWriteFailure { releasedResponseFailures.append(relay) }
            }
            else if entry.pending[id] != nil { facts = ["reservationID": id.uuidString, "disposition": "pending_identity_continues"] }
            else { facts = ["reservationID": id.uuidString, "disposition": "unresolved"]; unresolved = true }
            if facts["disposition"] as? String == "unresolved" { unresolved = true }
            releases.append(facts)
        }
        checkpoint.gatedSources.removeAll(); checkpoint.heldBytes = 0; checkpoint.revision += 1
        checkpoint.retiredSources.removeAll()
        // Every gate is revoked and every envelope is owned by its queued normal
        // pump before journal IO can fail or block the release evidence.
        for facts in releases {
            record(entry, facts.merging(["event": "checkpoint_source_released", "checkpointContract": captureCheckpointContract,
                "checkpointID": checkpoint.request.checkpointID], uniquingKeysWith: { _, new in new }))
        }
        if unresolved { checkpoint.releaseState = "unresolved"; checkpoint.state = "incomplete"; checkpoint.failure = "CHECKPOINT_RELEASE_OWNER_UNCONFIRMED" }
        if !entry.journalError.isEmpty { checkpoint.state = "incomplete"; checkpoint.failure = "CHECKPOINT_RELEASE_EVIDENCE_UNCONFIRMED" }
        checkpoint.journalThrough = entry.sequence + 1
        record(entry, ["event": "checkpoint_released", "checkpointContract": captureCheckpointContract,
            "checkpointID": checkpoint.request.checkpointID, "checkpoint": checkpoint.facts])
        for relay in releasedResponseFailures { relay.retireCheckpointResponseWriteFailure() }
        if !entry.journalError.isEmpty { checkpoint.state = "incomplete"; checkpoint.failure = "CHECKPOINT_RELEASE_EVIDENCE_UNCONFIRMED" }
        if let (request, completion) = checkpoint.requestedRelease {
            checkpoint.requestedRelease = nil
            finish(request, checkpointResult(entry, checkpoint), completion)
        }
    }
    private func failure(_ code: String) -> NSError { NSError(domain: code, code: 1) }
}

// Only this provider's serial queue accesses the journal. Pages bound IPC and
// memory; acknowledged segments may be reclaimed, unread segments never rotate.
// A failed append is sticky at the provider, so later records cannot hide a gap.
private final class EventJournal {
    static let pageEvents = 128
    static let pageBytes = 256 * 1024
    static let eventBytes = 32 * 1024
    let id: String
    private let directory: URL
    private struct Segment {
        let url: URL
        let first: UInt64
        var last: UInt64
        var bytes: Int
    }
    private var segments: [Segment] = []
    private var writer: Int32 = -1
    private(set) var failed = false
    private(set) var committed: UInt64 = 0
    private(set) var delivered: UInt64 = 0
    private(set) var appendedThrough: UInt64 = 0

    init() throws {
        let identifier = UUID().uuidString
        id = identifier
        directory = FileManager.default.temporaryDirectory.appendingPathComponent("vilox-source-" + identifier, isDirectory: true)
        try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: false, attributes: [.posixPermissions: 0o700])
    }
    deinit { if writer >= 0 { close(writer) } }

    func append(_ event: [String: Any], sequence: UInt64) throws {
        var data = try JSONSerialization.data(withJSONObject: event, options: [.sortedKeys])
        guard data.count <= Self.eventBytes else { throw failure("SOURCE_JOURNAL_EVENT_TOO_LARGE") }
        data.append(0x0a)
        if segments.isEmpty || segments[segments.count - 1].bytes + data.count > Self.pageBytes {
            if writer >= 0 { close(writer); writer = -1 }
            let url = directory.appendingPathComponent(String(sequence) + ".jsonl")
            writer = open(url.path, O_CREAT | O_EXCL | O_WRONLY, 0o600)
            guard writer >= 0 else { throw failure("SOURCE_JOURNAL_OPEN") }
            segments.append(Segment(url: url, first: sequence, last: sequence - 1, bytes: 0))
        }
        try data.withUnsafeBytes { raw in
            var offset = 0
            while offset < raw.count {
                let count = Darwin.write(writer, raw.baseAddress!.advanced(by: offset), raw.count - offset)
                if count < 0 && errno == EINTR { continue }
                guard count > 0 else { throw failure("SOURCE_JOURNAL_WRITE") }
                offset += count
            }
        }
        // Same-process pages read completed writes. Crash recovery is not
        // claimed here; durable evidence belongs to the host DB commit + ACK.
        segments[segments.count - 1].last = sequence
        segments[segments.count - 1].bytes += data.count
        appendedThrough = sequence
    }

    func acknowledge(_ after: UInt64) throws {
        guard after >= committed, after <= delivered else { throw failure("SOURCE_JOURNAL_COMMIT_INVALID") }
        committed = after
        // Keep the writable segment until it rolls; no per-event in-memory index.
        while !failed, segments.count > 1, segments[0].last <= committed {
            do { try FileManager.default.removeItem(at: segments[0].url) }
            catch { failed = true; throw error }
            segments.removeFirst()
        }
    }

    func page(after: UInt64, high: UInt64) throws -> [[String: Any]] {
        guard after == committed, high >= after else { throw failure("SOURCE_JOURNAL_CURSOR_INVALID") }
        do {
            var events: [[String: Any]] = [], bytes = 0, through = after
            for segment in segments where segment.last > after && segment.first <= high {
                // Each segment is bounded, including when the consumer has been idle.
                let data = try Data(contentsOf: segment.url)
                guard data.count == segment.bytes else { throw failure("SOURCE_JOURNAL_SEGMENT_INCOMPLETE") }
                for line in data.split(separator: 0x0a) {
                    guard let event = try JSONSerialization.jsonObject(with: Data(line)) as? [String: Any],
                          let sequence = (event["sequence"] as? NSNumber)?.uint64Value else { throw failure("SOURCE_JOURNAL_RECORD_INVALID") }
                    if sequence <= after { continue }
                    if sequence > high { break }
                    if events.count == Self.pageEvents || bytes + line.count > Self.pageBytes {
                        delivered = max(delivered, through)
                        return events
                    }
                    guard sequence == through + 1 else { throw failure("SOURCE_JOURNAL_SEQUENCE_GAP") }
                    events.append(event); bytes += line.count; through = sequence
                }
            }
            delivered = max(delivered, through)
            return events
        } catch {
            failed = true
            throw error
        }
    }

    func closePreserving() throws {
        if writer >= 0 {
            let descriptor = writer
            writer = -1
            guard Darwin.close(descriptor) == 0 else { throw failure("SOURCE_JOURNAL_CLOSE") }
        }
    }
    func closeAndRemove() throws {
        if writer >= 0 {
            let descriptor = writer
            writer = -1
            guard Darwin.close(descriptor) == 0 else { throw failure("SOURCE_JOURNAL_CLOSE") }
        }
        // This exact UUID directory contains only this journal's committed data.
        // Never enumerate or clean another source's directory on stop.
        try FileManager.default.removeItem(at: directory)
        segments.removeAll()
    }

    private func failure(_ code: String) -> NSError { NSError(domain: code, code: Int(errno)) }
}

// The kernel checks the complete token, including pidversion; never resolve a
// bare PID that may have been recycled. This performs no disk/Security lookup.
// libproc requires PROC_PIDPATHINFO_MAXSIZE (4 * MAXPATHLEN); Swift cannot
// import that compound C macro.
private func kernelSourceIdentity(_ data: Data) -> (pid: pid_t, pidVersion: UInt32, path: String)? {
    guard data.count == MemoryLayout<audit_token_t>.size else { return nil }
    var token = audit_token_t()
    _ = withUnsafeMutableBytes(of: &token) { data.copyBytes(to: $0) }
    var path = [CChar](repeating: 0, count: 4 * Int(MAXPATHLEN))
    let count = proc_pidpath_audittoken(&token, &path, UInt32(path.count))
    guard count > 0, count < path.count else { return nil }
    return (pid_t(token.val.5), token.val.7, String(cString: path))
}

// Only preselected target flows reach Security, after handleNewFlow has returned.
// NE's opaque sourceAppUniqueIdentifier is not assumed to equal a CDHash. The
// Security resolves the static code from token-bound dynamic code; compare its
// prepared hash and recheck dynamic validity before opening the flow.
private func validateSourceIdentity(_ data: Data, executable: CaptureExecutable) throws {
    var code: SecCode?
    let copied = SecCodeCopyGuestWithAttributes(nil, [kSecGuestAttributeAudit: data] as CFDictionary, [], &code)
    guard copied == errSecSuccess, let code else { throw SourceIdentityRejection("audit_guest_code", "SOURCE_AUDIT_CODE_UNAVAILABLE", Int(copied)) }
    let valid = SecCodeCheckValidity(code, [], nil)
    guard valid == errSecSuccess else { throw SourceIdentityRejection("dynamic_validity", "SOURCE_CODE_INVALID", Int(valid)) }
    var staticCode: SecStaticCode?
    let staticResult = SecCodeCopyStaticCode(code, [], &staticCode)
    guard staticResult == errSecSuccess, let staticCode else { throw SourceIdentityRejection("static_code", "SOURCE_STATIC_CODE_UNAVAILABLE", Int(staticResult)) }
    var raw: CFDictionary?
    let information = SecCodeCopySigningInformation(staticCode, [], &raw)
    guard information == errSecSuccess, let info = raw as? [String: Any],
          let path = info[kSecCodeInfoMainExecutable as String] as? URL,
          path.resolvingSymlinksInPath().path == executable.path,
          info[kSecCodeInfoIdentifier as String] as? String == executable.signingID,
          let hash = info[kSecCodeInfoUnique as String] as? Data, executable.codeHashes.contains(hash) else {
        throw SourceIdentityRejection("prepared_identity", "SOURCE_PREPARED_CODE_IDENTITY_CHANGED", Int(information))
    }
    let revalidated = SecCodeCheckValidity(code, [], nil)
    guard revalidated == errSecSuccess else { throw SourceIdentityRejection("dynamic_revalidation", "SOURCE_CODE_REVALIDATION_FAILED", Int(revalidated)) }
}

private func applicationEndpoint(_ endpoint: Network.NWEndpoint) -> String? {
    guard case let .hostPort(host, port) = endpoint, port.rawValue > 0 else { return nil }
    let value = String(describing: host)
    guard !value.isEmpty, value.rangeOfCharacter(from: CharacterSet(charactersIn: "\r\n\t /\\")) == nil else { return nil }
    return value.contains(":") ? "[\(value)]:\(port.rawValue)" : "\(value):\(port.rawValue)"
}

private final class TCPRelay {
    // Native read/write notifications need not return after closeRead/closeWrite.
    // Their continuation owns only a weak relay capability, used on its queue.
    // Cancellation revokes that capability before the relay can be retired.
    private final class FlowContinuation {
        enum Kind { case read, write }
        let id = UUID()
        let kind: Kind
        let issuedEpoch: UInt64
        private let queue: DispatchQueue
        private let observeRead: (@escaping (UInt64, UInt64) -> Void) -> Void
        private weak var owner: TCPRelay?
        private var pending = true // queue only
        init(_ owner: TCPRelay, _ kind: Kind) {
            self.owner = owner; self.queue = owner.queue; self.kind = kind
            issuedEpoch = kind == .read ? owner.readEpoch() : 0
            observeRead = owner.observeRead
        }
        func resume(_ work: @escaping (TCPRelay) -> Void) {
            queue.async { self.enter(work) }
        }
        func resumeRead(_ work: @escaping (TCPRelay, UInt64, UInt64) -> Void) {
            observeRead { epoch, ordinal in self.enter { work($0, epoch, ordinal) } }
        }
        private func enter(_ work: (TCPRelay) -> Void) {
            guard pending, let owner else { return }
            pending = false; self.owner = nil
            owner.flowContinuations.removeValue(forKey: id)
            defer { owner.joined() }
            work(owner)
        }
        func cancel() { pending = false; owner = nil }
    }
    // The private CONNECT prefix uses contracts.NetworkStreamChunkBytes.
    private static let initialPrefixLimit = 262_144
    let flow: NEAppProxyTCPFlow
    let configuration: CaptureConfiguration
    let destination: String
    let connectionID: String
    let queue: DispatchQueue
    let event: ([String: Any]) -> Void
    let closed: () -> Void
    let admission: SourceAdmission
    let readEpoch: () -> UInt64
    let observeRead: (@escaping (UInt64, UInt64) -> Void) -> Void
    let holdBytes: (UInt64) -> Bool
    let checkpointChanged: () -> Void
    let checkpointFailed: (String) -> Void
    var connection: NWConnection?
    var finished = false
    var proxyEOF = false
    var readBytes = 0
    var writtenBytes = 0
    var response = Data()
    var firstData = Data()
    var closeError: Error?
    private enum CloseFailureOrigin: String {
        case other
        case carrierState = "carrier_state"
        case carrierReceive = "carrier_receive"
        case appResponseWrite = "app_response_write"
    }
    private var closeFailureOrigin: CloseFailureOrigin = .other
    var retired = false
    var requestStreamTerminal = "unfinished"
    var clientReadErrorDomain = ""
    var clientReadErrorCode: Int64 = 0
    var clientTerminalSend = "not_started"
    var clientTerminalSendErrorDomain = ""
    var clientTerminalSendErrorCode: Int64 = 0
    var initialPrefixBytes = 0
    var initialPrefixSHA256 = ""
    var clientSendCompletedBytes = 0
    var clientSendHasher = SHA256()
    private var clientObservedHasher = SHA256()
    private var ingressReady = false
    private var activeSendID = ""
    private var activeSendStart: UInt64 = 0
    private var activeSendEnd: UInt64 = 0
    private var terminalSendID = ""
    var hasPendingClientSend: Bool { !activeSendID.isEmpty || !terminalSendID.isEmpty }
    private var checkpointGate: SourceCheckpoint?
    private var checkpointFrontier: NativeSourceFrontier?
    private var checkpointResponseWriteFailure: Error?
    var hasCheckpointResponseWriteFailure: Bool { checkpointResponseWriteFailure != nil }
    private var responseWriteFailureAwaitingFinalSend: Error?
    var awaitingResponseFailureRetirement: Bool { responseWriteFailureAwaitingFinalSend != nil && !retired }
    private struct ClientRead {
        let readID: String
        let issuedEpoch, observationEpoch, observationOrdinal: UInt64
        let data: Data?
        let error: Error?
        let first: Bool
    }
    private var heldRead: ClientRead?
    private var pausedReadFirst: Bool?
    private var drainReason: String?
    private var callbacks = 0
    private var flowContinuations: [UUID: FlowContinuation] = [:]
    private var cancelledReadContinuations = 0
    private var cancelledWriteContinuations = 0
    private var connectionCancelled = false
    private var carrierStarted = false
    private var clientReadIssued = false
    private var clientReadIssuedCount = 0
    private var clientReadObservedCount = 0
    private var firstReadID = ""
    private var nativeOpenState = "opening"
    private var nativeOpenErrorDomain = ""
    private var nativeOpenErrorCode: Int64 = 0
    private var carrierCreated = false

    var hasUnissuedCheckpointInput: Bool {
        guard let checkpoint = checkpointGate, checkpoint.releaseState == "held",
              let frontier = checkpointFrontier else { return false }
        return frontier.inputPrefixState == "unissued" && !finished && !clientReadIssued && connection == nil && !ingressReady &&
            !hasPendingClientSend && flowContinuations.isEmpty && heldRead == nil && firstData.isEmpty &&
            readBytes == 0 && clientSendCompletedBytes == 0 && requestStreamTerminal == "unfinished" &&
            frontier.pendingReadID.isEmpty && frontier.precutSendID.isEmpty &&
            frontier.observedOffset == 0 && frontier.sendCompletedOffset == 0 &&
            frontier.observedSHA256 == captureSHA256(Data()) && frontier.sendCompletedSHA256 == frontier.observedSHA256
    }

    // The marker owns this exact first read, even after its callback has become
    // a next-epoch held envelope. Empty cut prefix is not a terminal/no-request.
    var hasPendingFirstReadCheckpointInput: Bool {
        guard let checkpoint = checkpointGate, checkpoint.releaseState == "held",
              let frontier = checkpointFrontier, frontier.inputPrefixState == "first_read_pending",
              !finished, nativeOpenState == "opened", !carrierCreated, connection == nil, !ingressReady,
              !hasPendingClientSend, firstData.isEmpty, clientSendCompletedBytes == 0,
              requestStreamTerminal == "unfinished", frontier.observedOffset == 0, frontier.sendCompletedOffset == 0,
              frontier.observedSHA256 == captureSHA256(Data()), frontier.sendCompletedSHA256 == frontier.observedSHA256,
              frontier.precutSendID.isEmpty, frontier.pendingReadID == firstReadID,
              frontier.pendingReadIssuedEpoch > 0, frontier.pendingReadIssuedEpoch <= checkpoint.cutEpoch,
              clientReadIssuedCount == 1 else { return false }
        if let held = heldRead {
            return held.first && held.error == nil && held.readID == firstReadID &&
                held.issuedEpoch == frontier.pendingReadIssuedEpoch && held.observationEpoch == checkpoint.nextEpoch &&
                held.observationOrdinal > checkpoint.markerOrdinal && flowContinuations.isEmpty &&
                clientReadObservedCount == 1 && readBytes == (held.data?.count ?? 0)
        }
        return clientReadObservedCount == 0 && readBytes == 0 && flowContinuations.count == 1 &&
            flowContinuations.values.contains { $0.kind == .read && $0.id.uuidString == firstReadID && $0.issuedEpoch == frontier.pendingReadIssuedEpoch }
    }

    var preservesCheckpointPrefix: Bool {
        guard preservesCheckpointRequestBytes, clientTerminalSend == "completed", !hasPendingClientSend else { return false }
        return closeError == nil ? cancelledWriteContinuations == 0 : closeFailureOrigin != .other
    }

    private var preservesCheckpointRequestBytes: Bool {
        guard let checkpoint = checkpointGate, checkpoint.releaseState == "held",
              checkpoint.state == "settling" || checkpoint.state == "producer_ready",
              let frontier = checkpointFrontier, frontier.hostAssociation == "connected", frontier.inputPrefixState == "carrier" else { return false }
        return drainReason == nil && requestStreamTerminal == "eof" && activeSendID.isEmpty &&
            clientReadErrorDomain.isEmpty && clientReadErrorCode == 0 &&
            clientTerminalSendErrorDomain.isEmpty && clientTerminalSendErrorCode == 0 &&
            cancelledReadContinuations == 0 && heldRead == nil && !flowContinuations.values.contains(where: { $0.kind == .read }) &&
            UInt64(readBytes) == frontier.observedOffset && UInt64(clientSendCompletedBytes) == frontier.observedOffset &&
            observedSHA256() == frontier.observedSHA256 && sentSHA256() == frontier.observedSHA256 &&
            frontier.sendCompletedOffset == frontier.observedOffset && frontier.sendCompletedSHA256 == frontier.observedSHA256
    }

    // The gate also stops new sources from reading until the old cut is
    // published. An open failure on that side of the marker owns no cut bytes
    // and no input callback, so its normal joined retirement can release it.
    var nextEpochOpenFailureBeforeInput: Bool {
        guard let checkpoint = checkpointGate, checkpoint.releaseState == "held",
              checkpointFrontier == nil, checkpoint.admittedAfterMarker(admission) else { return false }
        return nativeOpenState == "open_failed" && !carrierCreated && !carrierStarted && !ingressReady &&
            !hasPendingClientSend && !clientReadIssued && clientReadIssuedCount == 0 && clientReadObservedCount == 0 &&
            flowContinuations.isEmpty && heldRead == nil && firstData.isEmpty && drainReason == nil &&
            readBytes == 0 && writtenBytes == 0 && clientSendCompletedBytes == 0 &&
            requestStreamTerminal == "unfinished" && clientTerminalSend == "not_started"
    }

    init(flow: NEAppProxyTCPFlow, configuration: CaptureConfiguration, destination: String, connectionID: String,
         queue: DispatchQueue, admission: SourceAdmission, readEpoch: @escaping () -> UInt64,
         observeRead: @escaping (@escaping (UInt64, UInt64) -> Void) -> Void,
         holdBytes: @escaping (UInt64) -> Bool, checkpointChanged: @escaping () -> Void,
         checkpointFailed: @escaping (String) -> Void,
         event: @escaping ([String: Any]) -> Void, closed: @escaping () -> Void) {
        self.flow = flow; self.configuration = configuration; self.destination = destination
        self.connectionID = connectionID; self.queue = queue; self.event = event; self.closed = closed
        self.admission = admission; self.readEpoch = readEpoch; self.observeRead = observeRead
        self.holdBytes = holdBytes; self.checkpointChanged = checkpointChanged; self.checkpointFailed = checkpointFailed
    }
    private func begin() { callbacks += 1 }
    private func joined() { callbacks -= 1; precondition(callbacks >= 0); retire() }
    private func beginFlow(_ kind: FlowContinuation.Kind) -> FlowContinuation {
        let continuation = FlowContinuation(self, kind)
        flowContinuations[continuation.id] = continuation
        begin()
        if kind == .read {
            clientReadIssued = true
            clientReadIssuedCount += 1
            event(["event": "client_read_issued", "checkpointContract": captureCheckpointContract,
                "readID": continuation.id.uuidString, "issuedEpoch": continuation.issuedEpoch, "issuedAfterOffset": readBytes])
        }
        return continuation
    }
    private func closeFlow(_ error: Error?) {
        flow.closeReadWithError(error); flow.closeWriteWithError(error)
        // Only read/write work that has not entered the serial queue is revoked.
        // Entered work still owns its count until joined(); open and NW callbacks
        // are never revoked and must actually complete before retire().
        for continuation in flowContinuations.values {
            continuation.cancel()
            switch continuation.kind {
            case .read: cancelledReadContinuations += 1
            case .write: cancelledWriteContinuations += 1
            }
        }
        callbacks -= flowContinuations.count
        flowContinuations.removeAll()
        precondition(callbacks >= 0)
    }
    private func markReadError(_ error: Error) {
        if requestStreamTerminal == "unfinished" { requestStreamTerminal = "read_error" }
        let facts = captureErrorFacts(error)
        clientReadErrorDomain = facts.domain
        clientReadErrorCode = facts.code
    }
    private func markRequestTerminal(_ terminal: String) {
        if requestStreamTerminal == "unfinished" { requestStreamTerminal = terminal }
    }
    private func beginPayloadSend(_ data: Data) {
        precondition(activeSendID.isEmpty)
        activeSendID = UUID().uuidString; activeSendStart = UInt64(clientSendCompletedBytes)
        activeSendEnd = activeSendStart + UInt64(data.count)
        event(["event": "client_payload_send_issued", "checkpointContract": captureCheckpointContract,
            "sendID": activeSendID, "byteStart": activeSendStart, "byteEnd": activeSendEnd, "payloadSha256": captureSHA256(data)])
    }
    private func completePayloadSend(_ data: Data) {
        clientSendCompletedBytes += data.count
        clientSendHasher.update(data: data)
        let sendID = activeSendID
        activeSendID = ""
        event(["event": "client_payload_send_completed", "checkpointContract": captureCheckpointContract,
            "sendID": sendID, "byteStart": activeSendStart, "byteEnd": activeSendEnd,
            "sendCompletedOffset": clientSendCompletedBytes, "sendCompletedSha256": sentSHA256()])
        if let frontier = checkpointFrontier { updateCheckpoint(frontier) }
        checkpointChanged()
    }
    private func failPayloadSend(_ error: Error) {
        let sendID = activeSendID, failure = captureErrorFacts(error)
        activeSendID = ""
        event(["event": "client_payload_send_failed", "sendID": sendID,
            "byteStart": activeSendStart, "byteEnd": activeSendEnd,
            "errorDomain": failure.domain, "errorCode": failure.code])
    }
    private func sentSHA256() -> String {
        let hasher = clientSendHasher
        return hasher.finalize().map { String(format: "%02x", $0) }.joined()
    }
    private func observedSHA256() -> String {
        let hasher = clientObservedHasher
        return hasher.finalize().map { String(format: "%02x", $0) }.joined()
    }

    private var hasUnissuedInputAtMarker: Bool {
        !finished && !clientReadIssued && !carrierCreated && connection == nil && !ingressReady &&
            !hasPendingClientSend && flowContinuations.isEmpty && heldRead == nil && firstData.isEmpty &&
            readBytes == 0 && clientSendCompletedBytes == 0 && requestStreamTerminal == "unfinished"
    }

    func gateCheckpoint(_ checkpoint: SourceCheckpoint) { checkpointGate = checkpoint }
    func settleCheckpointIdentity(_ checkpoint: SourceCheckpoint, frontier: NativeSourceFrontier) -> Bool {
        guard checkpoint.releaseState == "held", checkpoint.state == "settling",
              frontier.identityState == "pending", frontier.inputPrefixState == "unresolved",
              frontier.admission.id == admission.id, frontier.admission.sourceEpoch == admission.sourceEpoch,
              frontier.admission.ordinal == admission.ordinal, admission.sourceEpoch <= checkpoint.cutEpoch,
              admission.ordinal < checkpoint.markerOrdinal, hasUnissuedInputAtMarker,
              frontier.observedOffset == 0, frontier.sendCompletedOffset == 0,
              frontier.observedSHA256 == observedSHA256(), frontier.sendCompletedSHA256 == sentSHA256(),
              frontier.pendingReadID.isEmpty, frontier.pendingReadIssuedEpoch == 0, frontier.precutSendID.isEmpty else { return false }
        gateCheckpoint(checkpoint)
        checkpointFrontier = frontier
        frontier.identityState = "verified"; frontier.inputPrefixState = "unissued"
        return true
    }
    func freezeCheckpoint(_ checkpoint: SourceCheckpoint) -> NativeSourceFrontier {
        gateCheckpoint(checkpoint)
        let pending = flowContinuations.values.first { $0.kind == .read }
        let frontier = NativeSourceFrontier(admission, observed: UInt64(readBytes), observedSHA256: observedSHA256(),
            sent: UInt64(clientSendCompletedBytes), sentSHA256: sentSHA256(), pendingReadID: pending?.id.uuidString ?? "",
            pendingReadIssuedEpoch: pending?.issuedEpoch ?? 0, sendID: activeSendID.isEmpty ? terminalSendID : activeSendID,
            hostAssociation: ingressReady ? "connected" : "pending")
        if hasUnissuedInputAtMarker { frontier.inputPrefixState = "unissued" }
        else if let pending, pending.id.uuidString == firstReadID, nativeOpenState == "opened", !carrierCreated,
                clientReadIssuedCount == 1, clientReadObservedCount == 0, readBytes == 0,
                clientSendCompletedBytes == 0, !hasPendingClientSend, firstData.isEmpty, heldRead == nil {
            frontier.inputPrefixState = "first_read_pending"
        } else { frontier.inputPrefixState = "carrier" }
        checkpointFrontier = frontier
        return frontier
    }
    func updateCheckpoint(_ frontier: NativeSourceFrontier) {
        frontier.sendCompletedOffset = UInt64(clientSendCompletedBytes)
        frontier.sendCompletedSHA256 = sentSHA256()
        frontier.hostAssociation = ingressReady ? "connected" : "pending"
    }
    func releaseCheckpoint(_ id: String) -> [String: Any] {
        guard checkpointGate?.request.checkpointID == id else {
            return ["connectionID": connectionID, "disposition": "unresolved"]
        }
        let frontier = checkpointFrontier
        let held = heldRead, paused = pausedReadFirst
        // Preserve release provenance before revoking this one gate. The normal
        // pump receives the same envelope once; an outstanding SDK read stays owned.
        var release: [String: Any] = ["connectionID": connectionID,
            "disposition": held != nil ? "handed_to_pump" : paused != nil ? "read_resumed" : "original_operation_continues"]
        if let frontier, frontier.inputPrefixState == "first_read_pending" {
            release["readID"] = frontier.pendingReadID
            release["issuedEpoch"] = frontier.pendingReadIssuedEpoch
            release["readDisposition"] = held == nil ? "pending" : "held"
            release["observationEpoch"] = held?.observationEpoch ?? 0
            release["observationOrdinal"] = held?.observationOrdinal ?? 0
        }
        checkpointGate = nil; checkpointFrontier = nil
        heldRead = nil; pausedReadFirst = nil
        if hasCheckpointResponseWriteFailure, !finished {
            if let failure = checkpointResponseWriteFailure, let held, !held.first, held.error == nil,
               let data = held.data, !data.isEmpty, let connection, case .ready = connection.state {
                // The failure was writing the app response. The original read
                // would already have reached the request pump without the cut.
                // Hand it back once and close without reading more app input.
                checkpointResponseWriteFailure = nil
                queue.async {
                    guard !self.finished else { return }
                    self.send(data, retireAfterResponseFailure: failure)
                }
                return release
            }
            // With no usable held read, retire the failed response once the
            // gate has been released.
            return ["connectionID": connectionID, "disposition": "original_operation_continues"]
        }
        // This can only still be pending on failure, cancellation or expiry.
        // Cancel the original carrier normally; do not certify its final send.
        if let failure = responseWriteFailureAwaitingFinalSend, !finished {
            closeAfterTransportFailure(failure, origin: .appResponseWrite)
        }
        if finished { return ["connectionID": connectionID, "disposition": "already_terminal"] }
        if held != nil || paused != nil {
            queue.async {
                guard !self.finished else { return }
                if let held { self.applyClientRead(held) }
                else if let paused { if paused { self.readFirst() } else { self.readNext() } }
            }
        }
        return release
    }

    func retireCheckpointResponseWriteFailure() {
        guard let failure = checkpointResponseWriteFailure else { return }
        checkpointResponseWriteFailure = nil
        closeAfterTransportFailure(failure, origin: .appResponseWrite)
    }

    private func observeClientRead(_ data: Data?, error: Error?, first: Bool, ticket: FlowContinuation, epoch: UInt64, ordinal: UInt64) {
        guard !finished else { return }
        clientReadObservedCount += 1
        let start = readBytes
        if let data, !data.isEmpty { readBytes += data.count; clientObservedHasher.update(data: data) }
        var facts: [String: Any] = ["event": "client_read_observed", "checkpointContract": captureCheckpointContract,
            "readID": ticket.id.uuidString, "issuedEpoch": ticket.issuedEpoch, "observationEpoch": epoch,
            "observationOrdinal": ordinal, "byteStart": start, "byteEnd": readBytes,
            "observedSha256": observedSHA256(), "nativeEOF": error == nil && (data?.isEmpty ?? true)]
        if let error { let failure = captureErrorFacts(error); facts["errorDomain"] = failure.domain; facts["errorCode"] = failure.code }
        event(facts)
        let input = ClientRead(readID: ticket.id.uuidString, issuedEpoch: ticket.issuedEpoch, observationEpoch: epoch, observationOrdinal: ordinal, data: data, error: error, first: first)
        if let gate = checkpointGate, epoch > gate.cutEpoch, !canFinishCheckpointRequest(input, gate: gate) {
            if error != nil { checkpointFailed("CHECKPOINT_UNSCOPED_READ_ERROR") }
            if checkpointGate != nil && holdBytes(UInt64(data?.count ?? 0)) {
                precondition(heldRead == nil)
                heldRead = input
                checkpointChanged()
                return
            }
        }
        applyClientRead(input)
    }

    // The gate holds new payload. The original pending read of an already
    // settled carrier can report EOF without extending its byte frontier.
    // Let that read finish the existing send half instead of leaving it open
    // until release. A failed send or abnormal close still invalidates the cut.
    private func canFinishCheckpointRequest(_ input: ClientRead, gate: SourceCheckpoint) -> Bool {
        guard gate.releaseState == "held", gate.state == "settling" || gate.state == "producer_ready",
              let frontier = checkpointFrontier, frontier.inputPrefixState == "carrier", frontier.hostAssociation == "connected",
              !input.first, input.error == nil, input.data?.isEmpty ?? true,
              input.readID == frontier.pendingReadID, input.issuedEpoch == frontier.pendingReadIssuedEpoch,
              input.issuedEpoch > 0, input.issuedEpoch <= gate.cutEpoch, input.observationEpoch == gate.nextEpoch,
              input.observationOrdinal > gate.markerOrdinal, heldRead == nil, !hasPendingClientSend,
              connection != nil, ingressReady, requestStreamTerminal == "unfinished" else { return false }
        return UInt64(readBytes) == frontier.observedOffset && UInt64(clientSendCompletedBytes) == frontier.observedOffset &&
            observedSHA256() == frontier.observedSHA256 && sentSHA256() == frontier.observedSHA256 &&
            frontier.sendCompletedOffset == frontier.observedOffset && frontier.sendCompletedSHA256 == frontier.observedSHA256
    }

    private func applyClientRead(_ input: ClientRead) {
        if let error = input.error { markReadError(error); close(error); return }
        guard let data = input.data, !data.isEmpty else {
            markRequestTerminal("eof")
            if input.first { close(nil); return }
            terminalSendID = UUID().uuidString
            event(["event": "client_terminal_send_issued", "sendID": terminalSendID,
                "byteOffset": clientSendCompletedBytes, "requestStreamTerminal": requestStreamTerminal,
                "readID": input.readID, "observationEpoch": input.observationEpoch, "observationOrdinal": input.observationOrdinal])
            begin()
            connection?.send(content: nil, contentContext: .finalMessage, isComplete: true, completion: .contentProcessed { error in
                defer { self.joined() }
                let sendID = self.terminalSendID
                self.terminalSendID = ""
                if let error {
                    let failure = captureErrorFacts(error)
                    self.event(["event": "client_terminal_send_failed", "sendID": sendID,
                        "byteOffset": self.clientSendCompletedBytes, "errorDomain": failure.domain, "errorCode": failure.code])
                    self.terminalSendFailed(error); self.close(error)
                } else {
                    self.clientTerminalSend = "completed"
                    self.event(["event": "client_terminal_send_completed", "sendID": sendID, "byteOffset": self.clientSendCompletedBytes])
                    if let failure = self.responseWriteFailureAwaitingFinalSend {
                        self.closeAfterTransportFailure(failure, origin: .appResponseWrite)
                        return
                    }
                    self.checkpointChanged()
                    self.finishAfterHalfCloses()
                }
            })
            return
        }
        if input.first {
            firstData.append(data)
            let prefix = String(data: firstData.prefix(8), encoding: .ascii) ?? ""
            let proto = firstData.first == 22 ? "tls" : ["GET ", "POST ", "PUT ", "HEAD ", "DELETE ", "OPTIONS ", "CONNECT ", "PATCH ", "TRACE ", "PRI * "].contains(where: { prefix.hasPrefix($0) }) ? "http" : "opaque"
            connect(proto)
        } else { send(data) }
    }
    private func terminalSendFailed(_ error: Error) {
        clientTerminalSend = "failed"
        let facts = captureErrorFacts(error)
        clientTerminalSendErrorDomain = facts.domain
        clientTerminalSendErrorCode = facts.code
    }
    func start() {
        event(["event": "flow_selected"])
        begin()
        flow.open(withLocalFlowEndpoint: nil) { error in
            self.queue.async {
                defer { self.joined() }
                guard !self.finished else {
                    // A late successful open can establish the flow after the
                    // owner's earlier close; close it before joining this work.
                    self.closeFlow(captureFlowAbortError())
                    return
                }
                if let error {
                    let failure = captureErrorFacts(error)
                    self.nativeOpenState = "open_failed"
                    self.nativeOpenErrorDomain = failure.domain; self.nativeOpenErrorCode = failure.code
                    self.event(["event": "flow_open_failed", "errorDomain": failure.domain, "errorCode": failure.code])
                    self.close(error); return
                }
                self.nativeOpenState = "opened"
                self.event(["event": "flow_opened"])
                self.readFirst()
            }
        }
    }
    func readFirst() {
        guard !finished else { return }
        if checkpointGate != nil { pausedReadFirst = true; return }
        let continuation = beginFlow(.read)
        firstReadID = continuation.id.uuidString
        flow.readData { data, error in
            continuation.resumeRead { relay, epoch, ordinal in
                relay.observeClientRead(data, error: error, first: true, ticket: continuation, epoch: epoch, ordinal: ordinal)
            }
        }
    }
    func connect(_ proto: String) {
        guard !finished else { return }
        let c = NWConnection(host: Network.NWEndpoint.Host(configuration.proxyHost), port: Network.NWEndpoint.Port(rawValue: configuration.proxyPort)!, using: .tcp)
        carrierCreated = true
        connection = c
        c.stateUpdateHandler = { state in
            switch state {
            case .ready:
                guard !self.finished, !self.carrierStarted else { return }
                self.carrierStarted = true
                let prefixLength = min(self.firstData.count, Self.initialPrefixLimit)
                self.initialPrefixBytes = prefixLength
                self.initialPrefixSHA256 = captureSHA256(Data(self.firstData.prefix(prefixLength)))
                let request = "CONNECT \(self.destination) HTTP/1.1\r\nHost: \(self.destination)\r\nVilox-Capture-Token: \(self.configuration.ingressToken)\r\nVilox-Capture-Id: \(self.configuration.captureID)\r\nVilox-Capture-Generation: \(self.configuration.generation)\r\nVilox-App-Proxy-Protocol: \(proto)\r\nVilox-Tunnel-Connection-Id: \(self.connectionID)\r\nVilox-Tunnel-Initial-Prefix-Length: \(prefixLength)\r\n\r\n"
                var initial = Data(request.utf8)
                let payload = Data(self.firstData.prefix(prefixLength))
                initial.append(payload)
                self.beginPayloadSend(payload)
                self.begin()
                c.send(content: initial, completion: .contentProcessed { error in
                    defer { self.joined() }
                    if self.finished { return }
                    if let error { self.failPayloadSend(error); self.close(error); return }
                    self.completePayloadSend(payload)
                    self.firstData.removeFirst(prefixLength)
                    self.receiveHandshake(proto)
                })
            case .failed(let error): self.closeAfterTransportFailure(error, origin: .carrierState)
            case .cancelled:
                self.connectionCancelled = true
                self.markRequestTerminal("local_cancel")
                if !self.finished { self.close(NSError(domain: "INGRESS_CANCELLED", code: 1)) }
                self.retire()
            default: break
            }
        }
        c.start(queue: queue)
    }
    func receiveHandshake(_ proto: String) {
        begin()
        connection?.receive(minimumIncompleteLength: 1, maximumLength: 16384) { data, _, complete, error in
            defer { self.joined() }
            if self.finished { return }
            if let error { self.close(error); return }
            if let data { self.response.append(data) }
            if let range = self.response.range(of: Data("\r\n\r\n".utf8)) {
                let head = String(data: self.response[..<range.lowerBound], encoding: .utf8) ?? ""
                guard head.hasPrefix("HTTP/1.1 200 "), head.lowercased().contains("vilox-tunnel-connection-id: \(self.connectionID)") else { self.close(NSError(domain: "INGRESS_REJECTED", code: 1)); return }
                let tail = self.response[range.upperBound...]
                self.event(["event": "ingress_connected", "protocol": proto, "initialPrefixBytes": self.initialPrefixBytes,
                    "initialPrefixSha256": self.initialPrefixSHA256])
                self.ingressReady = true
                // Another source can keep the roster settling. Publish this
                // relay's association before a response can reach its flow.
                if let frontier = self.checkpointFrontier { self.updateCheckpoint(frontier) }
                self.checkpointChanged()
                let remaining = self.firstData
                self.firstData = Data(); self.response = Data()
                if remaining.isEmpty { self.readNext() } else { self.send(remaining) }
                if !tail.isEmpty {
                    self.write(Data(tail)) { $0.receiveProxy() }
                } else { self.receiveProxy() }
                return
            }
            if complete || self.response.count > 16384 { self.close(NSError(domain: "INGRESS_HANDSHAKE_INVALID", code: 1)); return }
            self.receiveHandshake(proto)
        }
    }
    func send(_ data: Data, retireAfterResponseFailure: Error? = nil) {
        guard !finished, let connection else { return }
        if let frontier = checkpointFrontier {
            precondition(UInt64(clientSendCompletedBytes) + UInt64(data.count) <= frontier.observedOffset)
        }
        beginPayloadSend(data)
        begin()
        connection.send(content: data, completion: .contentProcessed { error in
            defer { self.joined() }
            if self.finished { return }
            if let error { self.failPayloadSend(error); self.close(error); return }
            self.completePayloadSend(data)
            if let retireAfterResponseFailure {
                self.closeAfterTransportFailure(retireAfterResponseFailure, origin: .appResponseWrite)
            } else {
                self.readNext()
            }
        })
    }
    func readNext() {
        guard !finished else { return }
        if checkpointGate != nil { pausedReadFirst = false; return }
        let continuation = beginFlow(.read)
        flow.readData { next, error in
            continuation.resumeRead { relay, epoch, ordinal in
                relay.observeClientRead(next, error: error, first: false, ticket: continuation, epoch: epoch, ordinal: ordinal)
            }
        }
    }
    func receiveProxy() {
        guard !finished else { return }
        begin()
        connection?.receive(minimumIncompleteLength: 1, maximumLength: 65536) { data, _, complete, error in
            defer { self.joined() }
            if self.finished { return }
            if let error { self.closeAfterTransportFailure(error, origin: .carrierReceive); return }
            let next: (TCPRelay) -> Void = { relay in
                if complete {
                    relay.proxyEOF = true; relay.flow.closeWriteWithError(nil)
                    relay.finishAfterHalfCloses()
                } else { relay.receiveProxy() }
            }
            if let data, !data.isEmpty { self.write(data, next) } else { next(self) }
        }
    }
    private func finishAfterHalfCloses() {
        // A read EOF does not mean the carrier has finished its zero-byte
        // final send. Closing here earlier can cancel that exact send.
        if proxyEOF && clientTerminalSend == "completed" { close(nil) }
    }
    func write(_ data: Data, _ next: @escaping (TCPRelay) -> Void) {
        let continuation = beginFlow(.write)
        flow.write(data) { error in
            continuation.resume { relay in
                if relay.finished { return }
                if let error {
                    let failure = captureErrorFacts(error)
                    relay.event(["event": "response_write_failed", "writeID": continuation.id.uuidString,
                        "errorDomain": failure.domain, "errorCode": failure.code, "responseBytes": data.count])
                    relay.closeAfterTransportFailure(error, origin: .appResponseWrite)
                    return
                }
                relay.writtenBytes += data.count; next(relay)
            }
        }
    }
    private func closeAfterTransportFailure(_ error: Error, origin: CloseFailureOrigin) {
        guard !finished else { return }
        if origin == .appResponseWrite, holdsPostMarkerReadAtSealedPrefix || holdsSentPrefixWithReadPaused {
            // Keep the original failure until the host checks the frozen
            // request bytes and parser. No further app input can enter while
            // this read is paused or held by the checkpoint.
            checkpointResponseWriteFailure = error
            return
        }
        if origin == .appResponseWrite, !terminalSendID.isEmpty, preservesCheckpointRequestBytes {
            // The last request send is already owned by Network.framework.
            // A failure writing the response must not cancel that send first.
            // Keep the original failure and retire from the send callback.
            responseWriteFailureAwaitingFinalSend = error
            return
        }
        closeFailureOrigin = origin
        close(error)
    }
    private var holdsSentPrefixWithReadPaused: Bool {
        guard let gate = checkpointGate, gate.releaseState == "held",
              gate.state == "settling" || gate.state == "producer_ready",
              let frontier = checkpointFrontier, frontier.hostAssociation == "connected", frontier.inputPrefixState == "carrier",
              pausedReadFirst == false, heldRead == nil, frontier.pendingReadID.isEmpty,
              connection != nil, ingressReady, firstData.isEmpty, flowContinuations.isEmpty,
              drainReason == nil, requestStreamTerminal == "unfinished", !hasPendingClientSend,
              readBytes == clientSendCompletedBytes, readBytes > 0, UInt64(readBytes) == frontier.observedOffset,
              frontier.sendCompletedOffset == frontier.observedOffset else { return false }
        return frontier.sendCompletedSHA256 == frontier.observedSHA256 &&
            observedSHA256() == frontier.observedSHA256 && sentSHA256() == frontier.observedSHA256
    }
    private var holdsPostMarkerReadAtSealedPrefix: Bool {
        guard let gate = checkpointGate, gate.releaseState == "held", gate.state == "producer_ready",
              let frontier = checkpointFrontier, frontier.hostAssociation == "connected", frontier.inputPrefixState == "carrier",
              let held = heldRead, !held.first, held.error == nil, let payload = held.data, !payload.isEmpty,
              held.readID == frontier.pendingReadID, held.issuedEpoch == frontier.pendingReadIssuedEpoch,
              held.observationEpoch == gate.nextEpoch, held.observationOrdinal > gate.markerOrdinal else { return false }
        return drainReason == nil && requestStreamTerminal == "unfinished" && !hasPendingClientSend &&
            flowContinuations.isEmpty && clientSendCompletedBytes == readBytes - payload.count &&
            UInt64(clientSendCompletedBytes) == frontier.observedOffset && frontier.sendCompletedOffset == frontier.observedOffset &&
            frontier.sendCompletedSHA256 == frontier.observedSHA256 && sentSHA256() == frontier.observedSHA256
    }
    func close(_ error: Error?) {
        guard !finished else { return }
        finished = true
        closeError = error
        if checkpointGate != nil && !preservesCheckpointPrefix && !nextEpochOpenFailureBeforeInput {
            checkpointFailed("CHECKPOINT_SOURCE_TERMINAL")
        }
        closeFlow(error)
        if let connection { connection.cancel() } else { retire() }
    }
    func abortForDrain(_ reason: String) {
        guard !retired, drainReason == nil else { return }
        drainReason = reason
        markRequestTerminal("local_cancel")
        // An earlier close can still own open/NW callbacks. They retain their
        // real completion counts; pending flow I/O continuations are revoked.
        finished = true
        let error = captureFlowAbortError()
        closeFlow(error)
        if let connection { connection.cancel() } else { retire() }
    }
    func retire() {
        guard finished, callbacks == 0, (connection == nil || connectionCancelled), !retired else { return }
        retired = true
        connection?.stateUpdateHandler = nil; connection = nil
        // Joined means entered work returned and pending flow I/O work cannot
        // enter anymore, not that every passive SDK notification was delivered.
        var facts: [String: Any] = ["event": "flow_closed", "error": closeError?.localizedDescription ?? "", "clientReadBytes": readBytes, "clientWrittenBytes": writtenBytes, "callbacksJoined": true,
            "cancelledReadContinuations": cancelledReadContinuations, "cancelledWriteContinuations": cancelledWriteContinuations,
            "requestStreamTerminal": requestStreamTerminal, "clientTerminalSend": clientTerminalSend,
            "clientSendCompletedBytes": clientSendCompletedBytes,
            "clientObservedSha256": observedSHA256(),
            "clientSendCompletedSha256": clientSendHasher.finalize().map { String(format: "%02x", $0) }.joined(),
            "clientReadErrorDomain": clientReadErrorDomain, "clientReadErrorCode": clientReadErrorCode,
            "clientTerminalSendErrorDomain": clientTerminalSendErrorDomain, "clientTerminalSendErrorCode": clientTerminalSendErrorCode]
        if let closeError {
            let error = captureErrorFacts(closeError)
            facts["closeFailureOrigin"] = closeFailureOrigin.rawValue
            facts["closeErrorDomain"] = error.domain
            facts["closeErrorCode"] = error.code
        }
        var preCarrierKind = "unresolved"
        if !carrierCreated && !carrierStarted && !ingressReady && !hasPendingClientSend &&
            readBytes == 0 && writtenBytes == 0 && clientSendCompletedBytes == 0 &&
            cancelledReadContinuations == 0 && cancelledWriteContinuations == 0 && drainReason == nil {
            if nativeOpenState == "open_failed" && clientReadIssuedCount == 0 && clientReadObservedCount == 0 {
                preCarrierKind = "open_failed_before_carrier"
            } else if nativeOpenState == "opened" && requestStreamTerminal == "eof" && closeError == nil &&
                        clientReadIssuedCount == 1 && clientReadObservedCount == 1 {
                preCarrierKind = "eof_before_carrier"
            }
        }
        facts.merge(["preCarrierTerminalContract": "mac_app_proxy_pre_carrier_terminal_v1",
            "preCarrierTerminalKind": preCarrierKind, "carrierCreated": carrierCreated,
            "nativeOpenState": nativeOpenState, "nativeOpenErrorDomain": nativeOpenErrorDomain,
            "nativeOpenErrorCode": nativeOpenErrorCode, "clientReadIssuedCount": clientReadIssuedCount,
            "clientReadObservedCount": clientReadObservedCount, "firstReadID": firstReadID], uniquingKeysWith: { _, new in new })
        if let drainReason { facts["drainReason"] = drainReason }
        event(facts)
        closed()
    }
}

@main
struct ProviderMain {
    static func main() {
        autoreleasepool { NEProvider.startSystemExtensionMode() }
        dispatchMain()
    }
}
