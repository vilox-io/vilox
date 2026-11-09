import Foundation
import NetworkExtension
import SystemExtensions

private let providerID = "dev.vilox.simulatorcapture.provider"
private let captureDescription = "Vilox Simulator Capture"

final class Controller: NSObject, OSSystemExtensionRequestDelegate {
    private var observer: NSObjectProtocol?
    private var drainedProvider: Any = [:]
    func request(_ request: OSSystemExtensionRequest, foundProperties properties: [OSSystemExtensionProperties]) {
        output(["buildIdentity": buildIdentity, "properties": properties.map { ["bundleID": $0.bundleIdentifier, "enabled": $0.isEnabled, "awaitingUserApproval": $0.isAwaitingUserApproval] }]); exit(0)
    }
    func wait(_ manager: NETransparentProxyManager, for status: NEVPNStatus, operation: @escaping () throws -> Void) {
        observer = NotificationCenter.default.addObserver(forName: .NEVPNStatusDidChange, object: manager.connection, queue: .main) { _ in
            if manager.connection.status == status {
                output(["status": status.rawValue, "completed": true, "buildIdentity": buildIdentity, "provider": self.drainedProvider]); exit(0)
            }
            if manager.connection.status == .invalid { self.fail(NSError(domain: "PROVIDER_CONFIGURATION_INVALID", code: 1)) }
        }
        do { try operation() } catch { fail(error) }
        if manager.connection.status == status { output(["status": status.rawValue, "completed": true, "buildIdentity": buildIdentity, "provider": self.drainedProvider]); exit(0) }
        DispatchQueue.main.asyncAfter(deadline: .now() + 30) { self.fail(NSError(domain: "PROVIDER_TRANSITION_UNCONFIRMED", code: 1)) }
    }

    func request(_ request: OSSystemExtensionRequest, didFinishWithResult result: OSSystemExtensionRequest.Result) {
        output(["result": "activation_finished", "value": result.rawValue]); exit(0)
    }
    func request(_ request: OSSystemExtensionRequest, didFailWithError error: Error) {
        fail(error)
    }
    func requestNeedsUserApproval(_ request: OSSystemExtensionRequest) {
        output(["result": "system_approval_required", "providerID": providerID]); exit(2)
    }
    func request(_ request: OSSystemExtensionRequest, actionForReplacingExtension existing: OSSystemExtensionProperties, withExtension ext: OSSystemExtensionProperties) -> OSSystemExtensionRequest.ReplacementAction {
        // Replacement is a separate explicit operation; never replace a live
        // provider as an incidental activation of another capture session.
        return .cancel
    }
    func fail(_ error: Error) -> Never {
        output(["error": error.localizedDescription]); exit(1)
    }
    func run() {
        let arguments = CommandLine.arguments
        guard arguments.count >= 2 else { fail(NSError(domain: "Usage: status [after] | activate | configure config.json | stop | remove | deactivate", code: 1)) }
        let action = arguments[1]
        if action == "activation-status" {
            let request = OSSystemExtensionRequest.propertiesRequest(forExtensionWithIdentifier: providerID, queue: .main)
            request.delegate = self
            OSSystemExtensionManager.shared.submitRequest(request)
            return
        }
        if action == "activate" || action == "deactivate" {
            let request = action == "activate"
                ? OSSystemExtensionRequest.activationRequest(forExtensionWithIdentifier: providerID, queue: .main)
                : OSSystemExtensionRequest.deactivationRequest(forExtensionWithIdentifier: providerID, queue: .main)
            request.delegate = self
            OSSystemExtensionManager.shared.submitRequest(request)
            return
        }
        NETransparentProxyManager.loadAllFromPreferences { managers, error in
            if let error { self.fail(error) }
            let owned = (managers ?? []).filter { ($0.protocolConfiguration as? NETunnelProviderProtocol)?.providerBundleIdentifier == providerID }
            guard owned.count <= 1 else { self.fail(NSError(domain: "DUPLICATE_PROVIDER_CONFIGURATIONS", code: 1)) }
            let existing = owned.first
            let currentData = (existing?.protocolConfiguration as? NETunnelProviderProtocol)?.providerConfiguration?["captureConfiguration"] as? Data
            let current = currentData.flatMap { try? JSONDecoder().decode(CaptureConfiguration.self, from: $0) }
            var publicConfiguration = currentData.flatMap { try? JSONSerialization.jsonObject(with: $0) } as? [String: Any] ?? [:]
            publicConfiguration.removeValue(forKey: "ingressToken")
            if action == "status" {
                guard let manager = existing else { output(["installedConfiguration": false, "buildIdentity": buildIdentity]); exit(0) }
                let base: [String: Any] = ["installedConfiguration": true, "enabled": manager.isEnabled, "status": manager.connection.status.rawValue, "buildIdentity": buildIdentity, "configuration": publicConfiguration]
                guard manager.connection.status == .connected, let session = manager.connection as? NETunnelProviderSession else { output(base); exit(0) }
                do {
                    let request = try JSONSerialization.data(withJSONObject: ["action": "status", "after": arguments.count > 2 ? UInt64(arguments[2]) ?? 0 : 0])
                    try session.sendProviderMessage(request) { response in
                        if let response, let data = try? JSONSerialization.jsonObject(with: response) { output(base.merging(["provider": data], uniquingKeysWith: { _, new in new })) }
                        else { output(base.merging(["providerReadback": "unavailable"], uniquingKeysWith: { _, new in new })) }
                        exit(0)
                    }
                } catch { self.fail(error) }
                return
            }
            if action == "stop" {
                guard let manager = existing else { output(["installedConfiguration": false, "buildIdentity": buildIdentity]); exit(0) }
                guard arguments.count == 4, current?.captureID == arguments[2], current?.generation == arguments[3] else { self.fail(NSError(domain: "PROVIDER_STOP_OWNER_CHANGED", code: 1)) }
                guard manager.connection.status == .connected, let session = manager.connection as? NETunnelProviderSession else {
                    self.wait(manager, for: .disconnected) { manager.connection.stopVPNTunnel() }; return
                }
                do {
                    try session.sendProviderMessage(Data("{\"action\":\"drain\"}".utf8)) { data in
                        guard let data, let provider = try? JSONSerialization.jsonObject(with: data) else { self.fail(NSError(domain: "PROVIDER_DRAIN_UNCONFIRMED", code: 1)) }
                        self.drainedProvider = provider
                        self.wait(manager, for: .disconnected) { manager.connection.stopVPNTunnel() }
                    }
                } catch { self.fail(error) }
                return
            }
            if action == "remove" {
                guard let manager = existing else { output(["installedConfiguration": false, "buildIdentity": buildIdentity]); exit(0) }
                guard arguments.count == 4, current?.captureID == arguments[2], current?.generation == arguments[3] else { self.fail(NSError(domain: "PROVIDER_REMOVE_OWNER_CHANGED", code: 1)) }
                guard manager.connection.status == .disconnected || manager.connection.status == .invalid else { self.fail(NSError(domain: "STOP_AND_VERIFY_DISCONNECTED_BEFORE_REMOVE", code: 1)) }
                manager.removeFromPreferences { error in
                    if let error { self.fail(error) }; output(["configurationRemoved": true]); exit(0)
                }
                return
            }
            guard action == "configure", arguments.count == 3 else { self.fail(NSError(domain: "UNKNOWN_ACTION", code: 1)) }
            do {
                let data = arguments[2] == "-" ? FileHandle.standardInput.readDataToEndOfFile() : try Data(contentsOf: URL(fileURLWithPath: arguments[2]))
                let configuration = try JSONDecoder().decode(CaptureConfiguration.self, from: data)
                try configuration.validate()
                if let current, current.captureID != configuration.captureID { self.fail(NSError(domain: "PROVIDER_CONFIGURATION_OWNED_BY_ANOTHER_CAPTURE", code: 1)) }
                if let existing, existing.connection.status != .disconnected && existing.connection.status != .invalid { self.fail(NSError(domain: "PROVIDER_ALREADY_RUNNING_STOP_BEFORE_CONFIGURE", code: 1)) }
                let manager = existing ?? NETransparentProxyManager()
                let proto = NETunnelProviderProtocol()
                proto.providerBundleIdentifier = providerID
                proto.serverAddress = "127.0.0.1"
                proto.providerConfiguration = ["captureConfiguration": data]
                manager.protocolConfiguration = proto
                manager.localizedDescription = captureDescription
                manager.isEnabled = true
                manager.saveToPreferences { error in
                    if let error { self.fail(error) }
                    manager.loadFromPreferences { error in
                        if let error { self.fail(error) }
                        self.wait(manager, for: .connected) { try manager.connection.startVPNTunnel() }
                    }
                }
            } catch { self.fail(error) }
        }
    }
}

@main
struct ControllerMain {
    static func main() {
        let controller = Controller()
        controller.run()
        RunLoop.main.run()
        withExtendedLifetime(controller) {}
    }
}
