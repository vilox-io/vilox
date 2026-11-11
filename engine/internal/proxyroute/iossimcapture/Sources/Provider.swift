import Foundation
import Network
import NetworkExtension
import Security
import Darwin

// Transparent NE rules still admit host TCP. Non-target decisions therefore
// perform only metadata/path lookup and never wait for relay, Security or IO.
final class SimulatorCaptureProvider: NETransparentProxyProvider {
    private let queue = DispatchQueue(label: "dev.vilox.simulator-capture")
    private let identityQueue = DispatchQueue(label: "dev.vilox.simulator-capture.identity")
    private let admissionLock = NSLock()
    private final class Admission {
        let configuration: CaptureConfiguration
        let executables: [String: CaptureExecutable]
        let signingIDs: Set<String>
        var accepting = false // admissionLock only
        init(_ configuration: CaptureConfiguration) {
            self.configuration = configuration
            executables = Dictionary(uniqueKeysWithValues: configuration.executableScope!.map { ($0.path, $0) })
            signingIDs = Set(configuration.executableScope!.map { $0.signingID })
        }
    }
    private struct PendingFlow {
        let flow: NEAppProxyTCPFlow
        let source: [String: Any]
    }
    private var admission: Admission? // admissionLock only
    private var configuration: CaptureConfiguration? // queue only below
    private var pending: [UUID: PendingFlow] = [:]
    private var relays: [UUID: TCPRelay] = [:]
    private var journal: EventJournal?
    private var journalError = ""
    private var drained = false
    private var drainRequest: [String: Any]?
    private var sequence: UInt64 = 0
    private var stopCompletion: (() -> Void)?
    private var drainCompletion: ((Data?) -> Void)?
    private var draining = false

    override func startProxy(options: [String: Any]? = nil, completionHandler: @escaping (Error?) -> Void) {
        do {
            guard let p = protocolConfiguration as? NETunnelProviderProtocol,
                  let data = p.providerConfiguration?["captureConfiguration"] as? Data else { throw failure("CAPTURE_CONFIGURATION_REQUIRED") }
            let configuration = try JSONDecoder().decode(CaptureConfiguration.self, from: data)
            try configuration.validatePreparedScope()
            let journal = try EventJournal()
            let admission = Admission(configuration)
            admissionLock.lock()
            self.admission = admission
            queue.async {
                self.configuration = configuration
                self.draining = false
                self.journal = journal
                self.journalError = ""
                self.drained = false
                self.sequence = 0
            }
            admissionLock.unlock()
            let settings = NETransparentProxyNetworkSettings(tunnelRemoteAddress: "127.0.0.1")
            settings.includedNetworkRules = [
                NENetworkRule(remoteNetworkEndpoint: nil, remotePrefix: 0, localNetworkEndpoint: nil, localPrefix: 0, protocol: .TCP, direction: .outbound),
                NENetworkRule(destinationNetworkEndpoint: .hostPort(host: "127.0.0.1", port: .any), prefix: 32, protocol: .TCP),
                NENetworkRule(destinationNetworkEndpoint: .hostPort(host: "::1", port: .any), prefix: 128, protocol: .TCP)
            ]
            setTunnelNetworkSettings(settings) { error in
                self.admissionLock.lock()
                if self.admission === admission {
                    if error == nil { admission.accepting = true } else { self.admission = nil }
                }
                self.admissionLock.unlock()
                completionHandler(error)
            }
        } catch { completionHandler(error) }
    }

    override func handleNewFlow(_ flow: NEAppProxyFlow) -> Bool {
        guard let tcp = flow as? NEAppProxyTCPFlow else { return false }
        admissionLock.lock()
        let scope = admission.flatMap { $0.accepting ? $0 : nil }
        admissionLock.unlock()
        guard let scope, scope.signingIDs.contains(flow.metaData.sourceAppSigningIdentifier),
              let token = flow.metaData.sourceAppAuditToken,
              let identity = kernelSourceIdentity(token),
              let executable = scope.executables[identity.path],
              executable.signingID == flow.metaData.sourceAppSigningIdentifier else { return false }
        let configuration = scope.configuration
        let remote = tcp.remoteFlowEndpoint
        guard case let .hostPort(host, port) = remote,
              let destination = numericDestination(String(describing: host), String(port.rawValue)) else {
            admissionLock.lock()
            if admission === scope, scope.accepting {
                queue.async { self.record(["event": "source_not_captured", "reason": "numeric_original_destination_unavailable", "auditToken": token.base64EncodedString(), "simulatorID": executable.simulatorID]) }
            }
            admissionLock.unlock()
            return false
        }
        let id = UUID()
        let source: [String: Any] = ["sessionID": configuration.sessionID, "captureID": configuration.captureID, "generation": configuration.generation, "simulatorID": executable.simulatorID,
            "signingID": executable.signingID, "auditToken": token.base64EncodedString(),
            "pid": identity.pid, "executablePath": identity.path, "originalDestination": destination,
            "connectionID": id.uuidString.replacingOccurrences(of: "-", with: "").lowercased()]
        // Admission and retirement enqueue under the same tiny lock. Every true
        // return is registered before any later drain/stop fence; no queue.sync.
        admissionLock.lock()
        guard admission === scope, scope.accepting else { admissionLock.unlock(); return false }
        queue.async {
            self.pending[id] = PendingFlow(flow: tcp, source: source)
            self.identityQueue.async {
                let result = Result { try validateSourceIdentity(token, executable: executable) }
                self.queue.async {
                    // Drain may already have closed this pending flow. A late
                    // identity result must never open or relay it again.
                    guard let pending = self.pending.removeValue(forKey: id) else { return }
                    switch result {
                    case .failure(let error):
                        pending.flow.closeReadWithError(error); pending.flow.closeWriteWithError(error)
                        self.record(source.merging(["event": "source_not_captured", "reason": (error as NSError).domain, "errorCode": (error as NSError).code], uniquingKeysWith: { _, new in new }))
                        self.completeStopIfRetired()
                    case .success:
                        let relay = TCPRelay(flow: pending.flow, configuration: configuration, destination: destination,
                            connectionID: source["connectionID"] as! String, queue: self.queue,
                            event: { event in self.record(source.merging(event, uniquingKeysWith: { _, new in new })) },
                            closed: {
                                self.relays.removeValue(forKey: id)
                                self.completeStopIfRetired()
                            })
                        self.relays[id] = relay
                        relay.start()
                    }
                }
            }
        }
        admissionLock.unlock()
        return true
    }

    override func stopProxy(with reason: NEProviderStopReason, completionHandler: @escaping () -> Void) {
        admissionLock.lock()
        admission = nil
        queue.async {
            self.draining = true
            self.stopCompletion = completionHandler
            if !self.drained { self.record(["event": "provider_stop_requested", "remainingFlows": self.relays.count + self.pending.count, "reason": reason.rawValue]) }
            self.closePending("PROVIDER_STOPPED")
            for relay in Array(self.relays.values) { relay.close(self.failure("PROVIDER_STOPPED")) }
            self.completeStopIfRetired()
        }
        admissionLock.unlock()
    }

    override func handleAppMessage(_ messageData: Data, completionHandler: ((Data?) -> Void)? = nil) {
        guard let request = try? JSONSerialization.jsonObject(with: messageData) as? [String: Any],
              let action = request["action"] as? String, action == "status" || action == "drain" || action == "identity" else { completionHandler?(nil); return }
        if action == "identity" {
            queue.async {
                var value: [String: Any] = ["buildIdentity": buildIdentity]
                if let configuration = self.configuration {
                    value["sessionID"] = configuration.sessionID
                    value["captureID"] = configuration.captureID
                    value["generation"] = configuration.generation
                }
                completionHandler?(try? JSONSerialization.data(withJSONObject: value))
            }
            return
        }
        guard request["expectedBuildIdentity"] as? String == buildIdentity else { completionHandler?(nil); return }
        admissionLock.lock()
        guard let scope = admission,
              request["sessionID"] as? String == scope.configuration.sessionID,
              request["captureID"] as? String == scope.configuration.captureID,
              request["generation"] as? String == scope.configuration.generation else { admissionLock.unlock(); completionHandler?(nil); return }
        if action == "drain" { scope.accepting = false }
        queue.async {
            if action == "drain" && !self.drained {
                guard self.drainCompletion == nil else { completionHandler?(nil); return }
                self.draining = true
                self.drainRequest = request
                self.drainCompletion = completionHandler
                self.closePending("PROVIDER_DRAINED_BEFORE_IDENTITY_CONFIRMED")
                for relay in Array(self.relays.values) { relay.close(nil) }
                self.completeStopIfRetired()
                return
            }
            completionHandler?(self.readPage(request))
        }
        admissionLock.unlock()
    }

    private func closePending(_ reason: String) {
        let error = failure(reason)
        for pending in pending.values {
            pending.flow.closeReadWithError(error); pending.flow.closeWriteWithError(error)
            record(pending.source.merging(["event": "source_not_captured", "reason": reason], uniquingKeysWith: { _, new in new }))
        }
        pending.removeAll()
    }

    private func readPage(_ request: [String: Any]) -> Data? {
        guard let configuration, let journal,
              let after = (request["after"] as? NSNumber)?.uint64Value,
              let requestedHigh = (request["highWatermark"] as? NSNumber)?.uint64Value else { return nil }
        let high = requestedHigh == 0 ? sequence : requestedHigh
        var page: [[String: Any]] = []
        var error = journalError
        do {
            guard high <= sequence else { throw failure("SOURCE_JOURNAL_HIGH_WATERMARK_INVALID") }
            if let expected = request["journalID"] as? String, !expected.isEmpty, expected != journal.id { throw failure("SOURCE_JOURNAL_OWNER_CHANGED") }
            try journal.acknowledge(after)
            page = try journal.page(after: after, high: high)
        } catch let readError {
            error = (readError as NSError).domain
        }
        let through = (page.last?["sequence"] as? NSNumber)?.uint64Value ?? after
        return try? JSONSerialization.data(withJSONObject: [
            "buildIdentity": buildIdentity,
            "sessionID": configuration.sessionID, "captureID": configuration.captureID, "generation": configuration.generation,
            "journalID": journal.id, "activeFlows": relays.count + pending.count, "sequence": sequence,
            "after": after, "highWatermark": high, "through": through, "committedAfter": journal.committed,
            "more": through < high, "draining": draining, "drained": drained, "eventsLost": !error.isEmpty,
            "journalError": error, "events": page, "scope": "simulator-app-audit-token", "udpCaptured": false])
    }

    private func completeStopIfRetired() {
        guard relays.isEmpty, pending.isEmpty else { return }
        if let completion = drainCompletion, let request = drainRequest {
            drainCompletion = nil; drainRequest = nil
            record(["event": "provider_drained", "remainingFlows": 0])
            drained = true
            completion(readPage(request))
        }
        guard let completion = stopCompletion else { return }
        stopCompletion = nil
        if !drained { record(["event": "provider_stopped", "remainingFlows": 0]) }
        if drained, journalError.isEmpty, let journal, !journal.failed, journal.committed == sequence {
            do {
                try journal.closeAndRemove()
                NSLog("Vilox source_journal_cleanup outcome=removed journalID=%@ captureID=%@ generation=%@ committed=%llu", journal.id, configuration?.captureID ?? "", configuration?.generation ?? "", journal.committed)
            } catch {
                // Stop completion proves producer retirement, not file cleanup.
                // Preserve the original filesystem error in the source log.
                NSLog("Vilox source_journal_cleanup outcome=failed journalID=%@ captureID=%@ generation=%@ committed=%llu error=%@", journal.id, configuration?.captureID ?? "", configuration?.generation ?? "", journal.committed, error as NSError)
            }
        }
        completion()
    }

    private func record(_ data: [String: Any]) {
        sequence += 1
        guard journalError.isEmpty, let journal, let configuration else { return }
        let identity: [String: Any] = ["sequence": sequence, "time": Date().timeIntervalSince1970,
            "sessionID": configuration.sessionID, "captureID": configuration.captureID, "generation": configuration.generation, "journalID": journal.id]
        do { try journal.append(data.merging(identity, uniquingKeysWith: { _, new in new }), sequence: sequence) }
        catch { journalError = (error as NSError).domain }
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
private func kernelSourceIdentity(_ data: Data) -> (pid: pid_t, path: String)? {
    guard data.count == MemoryLayout<audit_token_t>.size else { return nil }
    var token = audit_token_t()
    _ = withUnsafeMutableBytes(of: &token) { data.copyBytes(to: $0) }
    var path = [CChar](repeating: 0, count: 4 * Int(MAXPATHLEN))
    let count = proc_pidpath_audittoken(&token, &path, UInt32(path.count))
    guard count > 0, count < path.count else { return nil }
    return (pid_t(token.val.5), String(cString: path))
}

// Only preselected target flows reach Security, after handleNewFlow has returned.
// NE's opaque sourceAppUniqueIdentifier is not assumed to equal a CDHash. The
// Security resolves the static code from token-bound dynamic code; compare its
// prepared hash and recheck dynamic validity before opening the flow.
private func validateSourceIdentity(_ data: Data, executable: CaptureExecutable) throws {
    var code: SecCode?
    let copied = SecCodeCopyGuestWithAttributes(nil, [kSecGuestAttributeAudit: data] as CFDictionary, [], &code)
    guard copied == errSecSuccess, let code else { throw NSError(domain: "SOURCE_AUDIT_CODE_UNAVAILABLE", code: Int(copied)) }
    let valid = SecCodeCheckValidity(code, [], nil)
    guard valid == errSecSuccess else { throw NSError(domain: "SOURCE_CODE_INVALID", code: Int(valid)) }
    var staticCode: SecStaticCode?
    let staticResult = SecCodeCopyStaticCode(code, [], &staticCode)
    guard staticResult == errSecSuccess, let staticCode else { throw NSError(domain: "SOURCE_STATIC_CODE_UNAVAILABLE", code: Int(staticResult)) }
    var raw: CFDictionary?
    let information = SecCodeCopySigningInformation(staticCode, [], &raw)
    guard information == errSecSuccess, let info = raw as? [String: Any],
          let path = info[kSecCodeInfoMainExecutable as String] as? URL,
          path.resolvingSymlinksInPath().path == executable.path,
          info[kSecCodeInfoIdentifier as String] as? String == executable.signingID,
          let hash = info[kSecCodeInfoUnique as String] as? Data, executable.codeHashes.contains(hash) else {
        throw NSError(domain: "SOURCE_PREPARED_CODE_IDENTITY_CHANGED", code: Int(information))
    }
    let revalidated = SecCodeCheckValidity(code, [], nil)
    guard revalidated == errSecSuccess else { throw NSError(domain: "SOURCE_CODE_REVALIDATION_FAILED", code: Int(revalidated)) }
}

private func numericDestination(_ host: String, _ port: String) -> String? {
    guard let p = UInt16(port), p > 0 else { return nil }
    var address4 = in_addr(), address6 = in6_addr()
    if inet_pton(AF_INET, host, &address4) == 1 { return "\(host):\(p)" }
    if inet_pton(AF_INET6, host, &address6) == 1 { return "[\(host)]:\(p)" }
    return nil
}

private final class TCPRelay {
    // The private CONNECT prefix uses contracts.NetworkStreamChunkBytes.
    private static let initialPrefixLimit = 262_144
    let flow: NEAppProxyTCPFlow
    let configuration: CaptureConfiguration
    let destination: String
    let connectionID: String
    let queue: DispatchQueue
    let event: ([String: Any]) -> Void
    let closed: () -> Void
    var connection: NWConnection?
    var finished = false
    var appEOF = false
    var proxyEOF = false
    var readBytes = 0
    var writtenBytes = 0
    var response = Data()
    var firstData = Data()
    var closeError: Error?
    var retired = false

    init(flow: NEAppProxyTCPFlow, configuration: CaptureConfiguration, destination: String, connectionID: String,
         queue: DispatchQueue, event: @escaping ([String: Any]) -> Void, closed: @escaping () -> Void) {
        self.flow = flow; self.configuration = configuration; self.destination = destination
        self.connectionID = connectionID; self.queue = queue; self.event = event; self.closed = closed
    }
    func start() {
        event(["event": "flow_selected"])
        flow.open(withLocalFlowEndpoint: nil) { error in
            self.queue.async {
                if let error { self.close(error); return }
                self.readFirst()
            }
        }
    }
    func readFirst() {
        flow.readData { data, error in
            self.queue.async {
                if self.finished { return }
                if let error { self.close(error); return }
                guard let data, !data.isEmpty else { self.close(nil); return }
                self.readBytes += data.count
                self.firstData.append(data)
                // Classification never waits for extra bytes on an unknown
                // protocol. A fragmented plain HTTP method may remain opaque;
                // all received bytes are forwarded unchanged through CONNECT.
                let prefix = String(data: self.firstData.prefix(8), encoding: .ascii) ?? ""
                let proto = self.firstData.first == 22 ? "tls" : ["GET ", "POST ", "PUT ", "HEAD ", "DELETE ", "OPTIONS ", "CONNECT ", "PATCH ", "TRACE ", "PRI * "].contains(where: { prefix.hasPrefix($0) }) ? "http" : "opaque"
                self.connect(proto)
            }
        }
    }
    func connect(_ proto: String) {
        guard !finished else { return }
        let c = NWConnection(host: NWEndpoint.Host(configuration.proxyHost), port: NWEndpoint.Port(rawValue: configuration.proxyPort)!, using: .tcp)
        connection = c
        c.stateUpdateHandler = { state in
            switch state {
            case .ready:
                let prefixLength = min(self.firstData.count, Self.initialPrefixLimit)
                let request = "CONNECT \(self.destination) HTTP/1.1\r\nHost: \(self.destination)\r\nVilox-Capture-Token: \(self.configuration.ingressToken)\r\nVilox-Capture-Id: \(self.configuration.captureID)\r\nVilox-Capture-Generation: \(self.configuration.generation)\r\nVilox-Tunnel-Protocol: \(proto)\r\nVilox-Tunnel-Connection-Id: \(self.connectionID)\r\nVilox-Tunnel-Initial-Prefix-Length: \(prefixLength)\r\n\r\n"
                var initial = Data(request.utf8)
                initial.append(self.firstData.prefix(prefixLength))
                c.send(content: initial, completion: .contentProcessed { error in
                    if self.finished { return }
                    if let error { self.close(error); return }
                    self.firstData.removeFirst(prefixLength)
                    self.receiveHandshake(proto)
                })
            case .failed(let error): self.close(error)
            case .cancelled:
                if !self.finished { self.closeError = NSError(domain: "INGRESS_CANCELLED", code: 1); self.finished = true }
                self.retire()
            default: break
            }
        }
        c.start(queue: queue)
    }
    func receiveHandshake(_ proto: String) {
        connection?.receive(minimumIncompleteLength: 1, maximumLength: 16384) { data, _, complete, error in
            if self.finished { return }
            if let error { self.close(error); return }
            if let data { self.response.append(data) }
            if let range = self.response.range(of: Data("\r\n\r\n".utf8)) {
                let head = String(data: self.response[..<range.lowerBound], encoding: .utf8) ?? ""
                guard head.hasPrefix("HTTP/1.1 200 "), head.lowercased().contains("vilox-tunnel-connection-id: \(self.connectionID)") else { self.close(NSError(domain: "INGRESS_REJECTED", code: 1)); return }
                let tail = self.response[range.upperBound...]
                self.event(["event": "ingress_connected", "protocol": proto])
                let remaining = self.firstData
                self.firstData = Data(); self.response = Data()
                if remaining.isEmpty { self.readNext() } else { self.send(remaining) }
                if !tail.isEmpty {
                    self.write(Data(tail)) { self.receiveProxy() }
                } else { self.receiveProxy() }
                return
            }
            if complete || self.response.count > 16384 { self.close(NSError(domain: "INGRESS_HANDSHAKE_INVALID", code: 1)); return }
            self.receiveHandshake(proto)
        }
    }
    func send(_ data: Data) {
        guard !finished else { return }
        connection?.send(content: data, completion: .contentProcessed { error in
            if self.finished { return }
            if let error { self.close(error); return }
            self.readNext()
        })
    }
    func readNext() {
        guard !finished else { return }
        flow.readData { next, error in
            self.queue.async {
                if self.finished { return }
                if let error { self.close(error); return }
                guard let next, !next.isEmpty else {
                    self.appEOF = true
                    self.connection?.send(content: nil, contentContext: .finalMessage, isComplete: true, completion: .contentProcessed { error in
                        if let error { self.close(error) } else if self.proxyEOF { self.close(nil) }
                    })
                    return
                }
                self.readBytes += next.count
                self.send(next)
            }
        }
    }
    func receiveProxy() {
        guard !finished else { return }
        connection?.receive(minimumIncompleteLength: 1, maximumLength: 65536) { data, _, complete, error in
            if self.finished { return }
            if let error { self.close(error); return }
            let next = {
                if complete {
                    self.proxyEOF = true; self.flow.closeWriteWithError(nil)
                    if self.appEOF { self.close(nil) }
                } else { self.receiveProxy() }
            }
            if let data, !data.isEmpty { self.write(data, next) } else { next() }
        }
    }
    func write(_ data: Data, _ next: @escaping () -> Void) {
        flow.write(data) { error in
            self.queue.async {
                if self.finished { return }
                if let error { self.close(error); return }
                self.writtenBytes += data.count; next()
            }
        }
    }
    func close(_ error: Error?) {
        guard !finished else { return }
        finished = true
        closeError = error
        flow.closeReadWithError(error); flow.closeWriteWithError(error)
        if let connection { connection.cancel() } else { retire() }
    }
    func retire() {
        guard !retired else { return }
        retired = true
        connection?.stateUpdateHandler = nil; connection = nil
        event(["event": "flow_closed", "error": closeError?.localizedDescription ?? "", "clientReadBytes": readBytes, "clientWrittenBytes": writtenBytes])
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
