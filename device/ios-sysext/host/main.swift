import Foundation
import NetworkExtension
import SystemExtensions

let providerBundleID = "dev.vilox.simulatorcapture.provider"

final class ActivationDelegate: NSObject, OSSystemExtensionRequestDelegate {
    var done = false
    var exitCode: Int32 = 1

    func request(_ request: OSSystemExtensionRequest, actionForReplacingExtension existing: OSSystemExtensionProperties, withExtension ext: OSSystemExtensionProperties) -> OSSystemExtensionRequest.ReplacementAction {
        return .replace
    }

    func requestNeedsUserApproval(_ request: OSSystemExtensionRequest) {
        FileHandle.standardOutput.write("NEEDS_APPROVAL\n".data(using: .utf8)!)
    }

    func request(_ request: OSSystemExtensionRequest, didFinishWithResult result: OSSystemExtensionRequest.Result) {
        FileHandle.standardOutput.write("ACTIVATED\n".data(using: .utf8)!)
        finish(0)
    }

    func request(_ request: OSSystemExtensionRequest, didFailWithError error: Error) {
        let nsError = error as NSError
        FileHandle.standardOutput.write("FAILED \(error.localizedDescription) domain=\(nsError.domain) code=\(nsError.code) userInfo=\(nsError.userInfo)\n".data(using: .utf8)!)
        finish(1)
    }

    private func finish(_ code: Int32) {
        guard !done else { return }
        done = true
        exitCode = code
        CFRunLoopStop(CFRunLoopGetMain())
    }
}

let arguments = CommandLine.arguments
let action = arguments.count > 1 ? arguments[1] : "activate"

if action == "configure" {
    // Reads one JSON document from stdin: {"simulators": {"<udid>": {"deviceID": "...", "port": 9101}}}
    // and installs it as the transparent proxy providerConfiguration, enabling the
    // configuration when at least one simulator is present.
    let input = FileHandle.standardInput.readDataToEndOfFile()
    guard let parsed = try? JSONSerialization.jsonObject(with: input) as? [String: Any],
          let simulators = parsed["simulators"] as? [String: [String: Any]] else {
        FileHandle.standardOutput.write("usage: vilox-ios-sysext-host configure < config.json\n".data(using: .utf8)!)
        exit(64)
    }
    configure(simulators: simulators)
} else if action == "status" {
    reportStatus()
} else if action == "activate" || action == "deactivate" {
    runActivation(action)
} else {
    FileHandle.standardOutput.write("usage: vilox-ios-sysext-host [activate|deactivate|configure|status]\n".data(using: .utf8)!)
    exit(64)
}

func runActivation(_ action: String) {
let delegate = ActivationDelegate()
let request: OSSystemExtensionRequest
if action == "activate" {
    request = OSSystemExtensionRequest.activationRequest(forExtensionWithIdentifier: providerBundleID, queue: .main)
} else {
    request = OSSystemExtensionRequest.deactivationRequest(forExtensionWithIdentifier: providerBundleID, queue: .main)
}
request.delegate = delegate
OSSystemExtensionManager.shared.submitRequest(request)
CFRunLoopRun()
exit(delegate.exitCode)
}

// manager loads (or creates) the single NETunnelProviderManager that owns the
// transparent proxy configuration for the capture provider.
func loadManager(_ completion: @escaping (NETunnelProviderManager?) -> Void) {
    NETunnelProviderManager.loadAllFromPreferences { managers, error in
        if let existing = managers?.first(where: { manager in
            (manager.protocolConfiguration as? NETunnelProviderProtocol)?.providerBundleIdentifier == providerBundleID
        }) {
            completion(existing)
            return
        }
        completion(nil)
    }
}

func configure(simulators: [String: [String: Any]]) {
    loadManager { existing in
        let manager = existing ?? NETunnelProviderManager()
        let proto = NETunnelProviderProtocol()
        proto.providerBundleIdentifier = providerBundleID
        proto.providerConfiguration = ["simulators": simulators]
        proto.serverAddress = "127.0.0.1"
        manager.protocolConfiguration = proto
        manager.localizedDescription = "Vilox Simulator Capture"
        manager.isEnabled = !simulators.isEmpty
        manager.saveToPreferences { error in
            if let error {
                FileHandle.standardOutput.write("FAILED \(error.localizedDescription)\n".data(using: .utf8)!)
                exit(1)
            }
            manager.loadFromPreferences { loadError in
                if let loadError {
                    FileHandle.standardOutput.write("FAILED \(loadError.localizedDescription)\n".data(using: .utf8)!)
                    exit(1)
                }
                if manager.isEnabled {
                    do {
                        try manager.connection.startVPNTunnel()
                    } catch {
                        // The tunnel may already be running; a start failure here is
                        // surfaced as a hard error rather than retried.
                        FileHandle.standardOutput.write("FAILED startVPNTunnel \(error.localizedDescription)\n".data(using: .utf8)!)
                        exit(1)
                    }
                }
                FileHandle.standardOutput.write("CONFIGURED enabled=\(manager.isEnabled) simulators=\(simulators.count)\n".data(using: .utf8)!)
                exit(0)
            }
        }
    }
    CFRunLoopRun()
}

func reportStatus() {
    loadManager { manager in
        guard let manager else {
            FileHandle.standardOutput.write("STATUS missing\n".data(using: .utf8)!)
            exit(0)
        }
        manager.loadFromPreferences { error in
            if let error {
                FileHandle.standardOutput.write("FAILED \(error.localizedDescription)\n".data(using: .utf8)!)
                exit(1)
            }
            let state = manager.connection.status.rawValue
            FileHandle.standardOutput.write("STATUS enabled=\(manager.isEnabled) connection=\(state)\n".data(using: .utf8)!)
            exit(0)
        }
    }
    CFRunLoopRun()
}
