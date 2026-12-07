import Foundation
import Network
import NetworkExtension
import Darwin

private func kernelSourceIdentity(_ data: Data) -> (pid: pid_t, path: String)? {
    guard data.count == MemoryLayout<audit_token_t>.size else { return nil }
    var token = audit_token_t()
    _ = withUnsafeMutableBytes(of: &token) { data.copyBytes(to: $0) }
    var path = [CChar](repeating: 0, count: 4 * Int(MAXPATHLEN))
    let count = proc_pidpath_audittoken(&token, &path, UInt32(path.count))
    guard count > 0, count < path.count else { return nil }
    return (pid_t(token.val.5), String(cString: path))
}

private let simulatorDevicesPrefix = "/Library/Developer/CoreSimulator/Devices/"

private func simulatorUDID(_ path: String) -> String? {
    guard let range = path.range(of: simulatorDevicesPrefix) else { return nil }
    let rest = path[range.upperBound...]
    guard let slash = rest.firstIndex(of: "/") else { return nil }
    return String(rest[..<slash])
}

private func endpointText(_ endpoint: Network.NWEndpoint) -> String? {
    guard case let .hostPort(host, port) = endpoint, port.rawValue > 0 else { return nil }
    let value = String(describing: host)
    guard !value.isEmpty, value.rangeOfCharacter(from: CharacterSet(charactersIn: "\r\n\t /\\")) == nil else { return nil }
    return value.contains(":") ? "[\(value)]:\(port.rawValue)" : "\(value):\(port.rawValue)"
}

private func isLoopbackEndpoint(_ endpoint: Network.NWEndpoint) -> Bool {
    guard case let .hostPort(host, _) = endpoint else { return false }
    if case let .ipv4(address) = host {
        return address.rawValue[0] == 127
    }
    if case let .ipv6(address) = host {
        var loopback = Data(repeating: 0, count: 16)
        loopback[15] = 1
        return address.rawValue == loopback
    }
    if case let .name(name, _) = host {
        return name == "localhost"
    }
    return false
}

private struct SimulatorTarget {
    let deviceID: String
    let port: Int
}

final class SimulatorCaptureProvider: NETransparentProxyProvider {
    private let queue = DispatchQueue(label: "dev.vilox.iossysext.capture")
    private var targets: [String: SimulatorTarget] = [:]

    override func startProxy(options: [String: Any]?, completionHandler: @escaping (Error?) -> Void) {
        if let configuration = (protocolConfiguration as? NETunnelProviderProtocol)?.providerConfiguration,
           let raw = configuration["simulators"] as? [String: [String: Any]] {
            var parsed: [String: SimulatorTarget] = [:]
            for (udid, value) in raw {
                guard let deviceID = value["deviceID"] as? String, let port = value["port"] as? Int else { continue }
                parsed[udid] = SimulatorTarget(deviceID: deviceID, port: port)
            }
            targets = parsed
        }
        let settings = NETransparentProxyNetworkSettings(tunnelRemoteAddress: "127.0.0.1")
        settings.includedNetworkRules = [
            NENetworkRule(remoteNetworkEndpoint: nil, remotePrefix: 0, localNetworkEndpoint: nil, localPrefix: 0, protocol: .TCP, direction: .outbound),
            NENetworkRule(remoteNetworkEndpoint: .hostPort(host: "127.0.0.0", port: .any), remotePrefix: 8, localNetworkEndpoint: nil, localPrefix: 0, protocol: .TCP, direction: .outbound),
            NENetworkRule(remoteNetworkEndpoint: .hostPort(host: "::1", port: .any), remotePrefix: 128, localNetworkEndpoint: nil, localPrefix: 0, protocol: .TCP, direction: .outbound),
        ]
        setTunnelNetworkSettings(settings) { error in
            completionHandler(error)
        }
    }

    override func stopProxy(with reason: NEProviderStopReason, completionHandler: @escaping () -> Void) {
        completionHandler()
    }

    override func handleNewFlow(_ flow: NEAppProxyFlow) -> Bool {
        guard let tcp = flow as? NEAppProxyTCPFlow,
              let token = flow.metaData.sourceAppAuditToken,
              let identity = kernelSourceIdentity(token),
              identity.pid != getpid(),
              let udid = simulatorUDID(identity.path),
              let target = targets[udid] else {
            return false
        }
        if isLoopbackEndpoint(tcp.remoteFlowEndpoint) {
            return false
        }
        let targetText = endpointText(tcp.remoteFlowEndpoint) ?? ""
        let header: [String: Any] = [
            "v": 1,
            "device": "ios-simulator",
            "udid": udid,
            "deviceID": target.deviceID,
            "pid": identity.pid,
            "signingID": flow.metaData.sourceAppSigningIdentifier,
            "path": identity.path,
            "target": targetText,
        ]
        guard let headerData = try? JSONSerialization.data(withJSONObject: header, options: [.sortedKeys]) else {
            return false
        }
        queue.async {
            self.relay(flow: tcp, port: target.port, header: headerData)
        }
        return true
    }

    private func relay(flow: NEAppProxyTCPFlow, port: Int, header: Data) {
        let connection = NWConnection(host: "127.0.0.1", port: NWEndpoint.Port(integerLiteral: UInt16(port)), using: .tcp)
        let state = RelayState(flow: flow, connection: connection)
        connection.stateUpdateHandler = { stateValue in
            switch stateValue {
            case .failed, .cancelled:
                state.close()
            default:
                break
            }
        }
        connection.start(queue: queue)
        var line = header
        line.append(0x0a)
        connection.send(content: line, completion: .contentProcessed { error in
            if error != nil {
                state.close()
                return
            }
            flow.open(withLocalFlowEndpoint: nil) { error in
                if error != nil {
                    state.close()
                    return
                }
                state.pumpFlowToConnection()
                state.pumpConnectionToFlow()
            }
        })
    }

    private final class RelayState {
        let flow: NEAppProxyTCPFlow
        let connection: NWConnection
        private var closed = false
        private let lock = NSLock()

        init(flow: NEAppProxyTCPFlow, connection: NWConnection) {
            self.flow = flow
            self.connection = connection
        }

        func close() {
            lock.lock()
            let already = closed
            closed = true
            lock.unlock()
            guard !already else { return }
            connection.cancel()
            flow.closeReadWithError(nil)
            flow.closeWriteWithError(nil)
        }

        func pumpFlowToConnection() {
            flow.readData { [weak self] data, error in
                guard let self else { return }
                guard error == nil, let data, !data.isEmpty else {
                    self.close()
                    return
                }
                self.connection.send(content: data, completion: .contentProcessed { sendError in
                    if sendError != nil {
                        self.close()
                        return
                    }
                    self.pumpFlowToConnection()
                })
            }
        }

        func pumpConnectionToFlow() {
            connection.receive(minimumIncompleteLength: 1, maximumLength: 262144) { [weak self] data, _, isComplete, error in
                guard let self else { return }
                if let data, !data.isEmpty {
                    self.flow.write(data, withCompletionHandler: { writeError in
                        if writeError != nil {
                            self.close()
                            return
                        }
                        self.pumpConnectionToFlow()
                    })
                    return
                }
                if error != nil || isComplete {
                    self.close()
                    return
                }
                self.pumpConnectionToFlow()
            }
        }
    }
}
