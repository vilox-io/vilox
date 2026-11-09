import Foundation
import Network
import NetworkExtension
import Security
import Darwin

// This provider never changes SCPreferences, DNS, routes, or application URLs.
// Flow selection is repeated for every new connection, including app relaunches.
final class SimulatorCaptureProvider: NETransparentProxyProvider {
    private let queue = DispatchQueue(label: "dev.vilox.simulator-capture")
    private var configuration: CaptureConfiguration?
    private var relays: [UUID: TCPRelay] = [:]
    private var events: [[String: Any]] = []
    private var sequence: UInt64 = 0
    private var stopCompletion: (() -> Void)?
    private var drainCompletion: ((Data?) -> Void)?
    private var draining = false

    override func startProxy(options: [String: Any]? = nil, completionHandler: @escaping (Error?) -> Void) {
        do {
            guard let p = protocolConfiguration as? NETunnelProviderProtocol,
                  let data = p.providerConfiguration?["captureConfiguration"] as? Data else { throw failure("CAPTURE_CONFIGURATION_REQUIRED") }
            let configuration = try JSONDecoder().decode(CaptureConfiguration.self, from: data)
            try configuration.validate()
            self.configuration = configuration
            self.draining = false
            self.events = []
            self.sequence = 0
            let settings = NETransparentProxyNetworkSettings(tunnelRemoteAddress: "127.0.0.1")
            settings.includedNetworkRules = [
                NENetworkRule(remoteNetworkEndpoint: nil, remotePrefix: 0, localNetworkEndpoint: nil, localPrefix: 0, protocol: .TCP, direction: .outbound),
                NENetworkRule(destinationNetworkEndpoint: .hostPort(host: "127.0.0.1", port: .any), prefix: 32, protocol: .TCP),
                NENetworkRule(destinationNetworkEndpoint: .hostPort(host: "::1", port: .any), prefix: 128, protocol: .TCP)
            ]
            setTunnelNetworkSettings(settings, completionHandler: completionHandler)
        } catch { completionHandler(error) }
    }

    override func handleNewFlow(_ flow: NEAppProxyFlow) -> Bool {
        queue.sync { acceptFlow(flow) }
    }

    private func acceptFlow(_ flow: NEAppProxyFlow) -> Bool {
        guard !draining, let configuration, let tcp = flow as? NEAppProxyTCPFlow,
              let token = flow.metaData.sourceAppAuditToken,
              let identity = sourceIdentity(token),
              let target = configuration.targets.first(where: {
                  targetMatches($0, path: identity.path, signingID: flow.metaData.sourceAppSigningIdentifier)
              }) else { return false }
        // A hostname lookup here could change the original address selected by
        // the App. Accept only the original numeric endpoint supplied by NE.
        let remote = tcp.remoteFlowEndpoint
        guard case let .hostPort(host, port) = remote,
              let destination = numericDestination("\(host)", String(port.rawValue)) else {
            queue.async { self.record(["event": "source_not_captured", "reason": "numeric_original_destination_unavailable", "auditToken": token.base64EncodedString(), "simulatorID": target.simulatorID]) }
            return false
        }
        let id = UUID()
        let source: [String: Any] = ["sessionID": configuration.sessionID, "captureID": configuration.captureID, "generation": configuration.generation, "simulatorID": target.simulatorID,
            "signingID": flow.metaData.sourceAppSigningIdentifier, "auditToken": token.base64EncodedString(),
            "pid": identity.pid, "executablePath": identity.path, "originalDestination": destination,
            "connectionID": id.uuidString.replacingOccurrences(of: "-", with: "").lowercased()]
        queue.async {
            let relay = TCPRelay(flow: tcp, configuration: configuration, destination: destination,
                connectionID: source["connectionID"] as! String, queue: self.queue,
                event: { event in self.record(source.merging(event, uniquingKeysWith: { _, new in new })) },
                closed: {
                    self.relays.removeValue(forKey: id)
                    self.completeStopIfRetired()
                })
            self.relays[id] = relay
            relay.start()
        }
        return true
    }

    override func stopProxy(with reason: NEProviderStopReason, completionHandler: @escaping () -> Void) {
        queue.async {
            self.configuration = nil
            self.stopCompletion = completionHandler
            self.record(["event": "provider_stop_requested", "remainingFlows": self.relays.count, "reason": reason.rawValue])
            let active = Array(self.relays.values)
            for relay in active { relay.close(self.failure("PROVIDER_STOPPED")) }
            self.completeStopIfRetired()
        }
    }

    override func handleAppMessage(_ messageData: Data, completionHandler: ((Data?) -> Void)? = nil) {
        queue.async {
            guard let request = try? JSONSerialization.jsonObject(with: messageData) as? [String: Any],
                  let action = request["action"] as? String, action == "status" || action == "drain" else { completionHandler?(nil); return }
            if action == "drain" {
                self.draining = true
                self.drainCompletion = completionHandler
                for relay in Array(self.relays.values) { relay.close(nil) }
                self.completeStopIfRetired()
                return
            }
            let after = (request["after"] as? NSNumber)?.uint64Value ?? 0
            let page = self.events.filter { ($0["sequence"] as? UInt64 ?? 0) > after }
            let first = self.events.first?["sequence"] as? UInt64 ?? self.sequence + 1
            completionHandler?(try? JSONSerialization.data(withJSONObject: ["sessionID": self.configuration?.sessionID ?? "", "captureID": self.configuration?.captureID ?? "", "generation": self.configuration?.generation ?? "", "activeFlows": self.relays.count, "sequence": self.sequence, "eventsLost": after + 1 < first, "events": page, "scope": "simulator-app-audit-token", "udpCaptured": false]))
        }
    }

    private func completeStopIfRetired() {
        guard relays.isEmpty else { return }
        if let completion = drainCompletion {
            drainCompletion = nil
            completion(try? JSONSerialization.data(withJSONObject: ["captureID": configuration?.captureID ?? "", "generation": configuration?.generation ?? "", "activeFlows": 0, "sequence": sequence, "events": events, "eventsLost": false]))
        }
        guard let completion = stopCompletion else { return }
        stopCompletion = nil
        record(["event": "provider_stopped", "remainingFlows": 0])
        completion()
    }

    private func record(_ data: [String: Any]) {
        sequence += 1
        events.append(data.merging(["sequence": sequence, "time": Date().timeIntervalSince1970], uniquingKeysWith: { _, new in new }))
        // Bounded diagnostics explicitly reports cursor loss. This is source
        // attribution evidence, not a substitute for Engine request archives.
        if events.count > 2048 { events.removeFirst(events.count - 2048) }
    }
    private func failure(_ code: String) -> NSError { NSError(domain: code, code: 1) }
}

private func targetMatches(_ target: CaptureTarget, path: String, signingID: String) -> Bool {
    let components = URL(fileURLWithPath: path).standardized.pathComponents
    guard let index = components.firstIndex(of: "Devices"), index > 0, components[index - 1] == "CoreSimulator", components.count > index + 5,
          components[index + 1].caseInsensitiveCompare(target.simulatorID) == .orderedSame,
          Array(components[(index + 2)...(index + 5)]) == ["data", "Containers", "Bundle", "Application"] else { return false }
    if target.appIDs.contains(signingID) { return true }
    // Embedded helpers may have their own signing identifier. Bind them to the
    // signed outer App bundle in this exact simulator, never a frozen PID list.
    let appIndex = index + 7
    guard components.count > appIndex, components[appIndex].hasSuffix(".app") else { return false }
    let appURL = URL(fileURLWithPath: NSString.path(withComponents: Array(components[...appIndex])))
    var root: SecStaticCode?
    guard SecStaticCodeCreateWithPath(appURL as CFURL, [], &root) == errSecSuccess, let root,
          SecStaticCodeCheckValidity(root, [], nil) == errSecSuccess else { return false }
    var information: CFDictionary?
    guard SecCodeCopySigningInformation(root, [], &information) == errSecSuccess,
          let identifier = (information as? [String: Any])?[kSecCodeInfoIdentifier as String] as? String else { return false }
    return target.appIDs.contains(identifier)
}

private func sourceIdentity(_ data: Data) -> (pid: pid_t, path: String)? {
    guard data.count == MemoryLayout<audit_token_t>.size else { return nil }
    // Security validates the complete audit token (including pidversion), not
    // just a PID that could have been recycled between callbacks.
    var code: SecCode?
    guard SecCodeCopyGuestWithAttributes(nil, [kSecGuestAttributeAudit: data] as CFDictionary, [], &code) == errSecSuccess,
          let code, SecCodeCheckValidity(code, [], nil) == errSecSuccess else { return nil }
    let pid = data.withUnsafeBytes { raw -> pid_t in
        var token = audit_token_t()
        withUnsafeMutableBytes(of: &token) { $0.copyBytes(from: raw) }
        return pid_t(token.val.5)
    }
    var staticCode: SecStaticCode?
    var url: CFURL?
    guard SecCodeCopyStaticCode(code, [], &staticCode) == errSecSuccess, let staticCode,
          SecCodeCopyPath(staticCode, [], &url) == errSecSuccess, let url,
          SecCodeCheckValidity(code, [], nil) == errSecSuccess else { return nil }
    return (pid, (url as URL).path)
}

private func numericDestination(_ host: String, _ port: String) -> String? {
    guard let p = UInt16(port), p > 0 else { return nil }
    var address4 = in_addr(), address6 = in6_addr()
    if inet_pton(AF_INET, host, &address4) == 1 { return "\(host):\(p)" }
    if inet_pton(AF_INET6, host, &address6) == 1 { return "[\(host)]:\(p)" }
    return nil
}

private final class TCPRelay {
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
                self.firstData.append(data)
                // Classification never waits for extra bytes on an unknown
                // protocol. A fragmented plain HTTP method may remain opaque;
                // all received bytes are replayed unchanged after CONNECT.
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
                let request = "CONNECT \(self.destination) HTTP/1.1\r\nHost: \(self.destination)\r\nVilox-Capture-Token: \(self.configuration.ingressToken)\r\nVilox-Capture-Id: \(self.configuration.captureID)\r\nVilox-Capture-Generation: \(self.configuration.generation)\r\nVilox-Tunnel-Protocol: \(proto)\r\nVilox-Tunnel-Connection-Id: \(self.connectionID)\r\n\r\n"
                c.send(content: Data(request.utf8), completion: .contentProcessed { error in
                    if let error { self.close(error); return }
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
                self.send(self.firstData)
                self.firstData = Data(); self.response = Data()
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
            self.readBytes += data.count
            self.flow.readData { next, error in
                self.queue.async {
                    if let error { self.close(error); return }
                    guard let next, !next.isEmpty else {
                        self.appEOF = true
                        self.connection?.send(content: nil, contentContext: .finalMessage, isComplete: true, completion: .contentProcessed { error in
                            if let error { self.close(error) } else if self.proxyEOF { self.close(nil) }
                        })
                        return
                    }
                    self.send(next)
                }
            }
        })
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
