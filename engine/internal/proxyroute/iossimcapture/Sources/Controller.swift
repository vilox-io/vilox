import Foundation
import NetworkExtension
import SystemExtensions
import CryptoKit
import Darwin

private let providerID = "dev.vilox.simulatorcapture.provider"
private let captureDescription = "Vilox Simulator Capture"

// One original configure writer. Each boundary is durable before the next NE
// operation, so a human permission wait never has to be inferred from silence.
private final class ConfigureJournal {
    let path: String
    private var value: [String: Any]
    init(path: String, operationID: String, hash: String, data: Data, configuration: CaptureConfiguration) throws {
        let directory = URL(fileURLWithPath: path).deletingLastPathComponent().path
        let attrs = try FileManager.default.attributesOfItem(atPath: directory)
        guard path.hasPrefix("/"), (attrs[.ownerAccountID] as? NSNumber)?.uint32Value == getuid(),
              ((attrs[.posixPermissions] as? NSNumber)?.intValue ?? 0) & 0o077 == 0,
              !FileManager.default.fileExists(atPath: path),
              SHA256.hash(data: data).map({ String(format: "%02x", $0) }).joined() == hash else {
            throw NSError(domain: "CONFIGURE_OPERATION_JOURNAL_INVALID", code: 1)
        }
        self.path = path
        value = ["operationID": operationID, "configurationHash": hash, "buildIdentity": buildIdentity,
                 "sessionID": configuration.sessionID, "captureID": configuration.captureID,
                 "generation": configuration.generation, "pid": getpid(), "terminal": false, "outcome": "pending"]
    }
    func record(_ stage: String, terminal: Bool = false, outcome: String = "pending", error: Error? = nil) throws {
        value["stage"] = stage; value["terminal"] = terminal; value["outcome"] = outcome
        if let error { let e = error as NSError; value["errorDomain"] = e.domain; value["errorCode"] = e.code }
        let data = try JSONSerialization.data(withJSONObject: value, options: [.sortedKeys])
        let directory = URL(fileURLWithPath: path).deletingLastPathComponent().path
        let temporary = directory + "/.receipt-" + UUID().uuidString
        let fd = open(temporary, O_CREAT | O_EXCL | O_WRONLY, 0o600)
        guard fd >= 0 else { throw NSError(domain: "CONFIGURE_OPERATION_JOURNAL_OPEN", code: Int(errno)) }
        defer { close(fd); unlink(temporary) }
        try data.withUnsafeBytes { bytes in
            var offset = 0
            while offset < bytes.count {
                let count = write(fd, bytes.baseAddress!.advanced(by: offset), bytes.count - offset)
                guard count > 0 else { throw NSError(domain: "CONFIGURE_OPERATION_JOURNAL_WRITE", code: Int(errno)) }
                offset += count
            }
        }
        guard fsync(fd) == 0, rename(temporary, path) == 0 else { throw NSError(domain: "CONFIGURE_OPERATION_JOURNAL_SYNC", code: Int(errno)) }
        let dir = open(directory, O_RDONLY)
        guard dir >= 0 else { throw NSError(domain: "CONFIGURE_OPERATION_JOURNAL_SYNC", code: Int(errno)) }
        defer { close(dir) }
        guard fsync(dir) == 0 else { throw NSError(domain: "CONFIGURE_OPERATION_JOURNAL_SYNC", code: Int(errno)) }
    }
    func cancellationRequested() throws -> Bool {
        guard FileManager.default.fileExists(atPath: path + ".cancel") else { return false }
        let data = try Data(contentsOf: URL(fileURLWithPath: path + ".cancel"))
        guard let request = try JSONSerialization.jsonObject(with: data) as? [String: Any],
              request["ID"] as? String == value["operationID"] as? String,
              request["ConfigurationHash"] as? String == value["configurationHash"] as? String,
              request["BuildIdentity"] as? String == value["buildIdentity"] as? String else {
            throw NSError(domain: "CONFIGURE_OPERATION_CANCEL_OWNER_CHANGED", code: 1)
        }
        return true
    }
}

final class Controller: NSObject, OSSystemExtensionRequestDelegate {
    private var configureJournal: ConfigureJournal?
    private var configureData: Data?
    private var observer: NSObjectProtocol?
    private var drainedProvider: Any = [:]
    func request(_ request: OSSystemExtensionRequest, foundProperties properties: [OSSystemExtensionProperties]) {
        output(["buildIdentity": buildIdentity, "properties": properties.map { ["bundleID": $0.bundleIdentifier, "enabled": $0.isEnabled, "awaitingUserApproval": $0.isAwaitingUserApproval] }]); exit(0)
    }
    private func stage(_ name: String) {
        do { try configureJournal?.record(name) } catch { journalFailure(error) }
    }
    private func journalFailure(_ error: Error) -> Never {
        let e = error as NSError
        FileHandle.standardError.write(Data(("CONFIGURE_OPERATION_JOURNAL_FAILED " + e.domain + " " + String(e.code) + "\n").utf8))
        exit(1)
    }
    private func completed(_ value: [String: Any]) -> Never {
        do { try configureJournal?.record("completed", terminal: true, outcome: "configured") } catch { journalFailure(error) }
        output(value); exit(0)
    }
    private func cancelBeforeActivation() {
        do {
            if try configureJournal?.cancellationRequested() == true {
                try configureJournal?.record("cancelled", terminal: true, outcome: "cancelled")
                output(["completed": true, "result": "configure_cancelled", "buildIdentity": buildIdentity]); exit(0)
            }
        } catch { journalFailure(error) }
    }
    func wait(_ manager: NETransparentProxyManager, for status: NEVPNStatus, operation: @escaping () throws -> Void) {
        observer = NotificationCenter.default.addObserver(forName: .NEVPNStatusDidChange, object: manager.connection, queue: .main) { _ in
            if manager.connection.status == status {
                self.completed(["status": status.rawValue, "completed": true, "buildIdentity": buildIdentity, "provider": self.drainedProvider])
            }
            if manager.connection.status == .invalid { self.fail(NSError(domain: "PROVIDER_CONFIGURATION_INVALID", code: 1)) }
        }
        do { try operation() } catch { fail(error) }
        if manager.connection.status == status { self.completed(["status": status.rawValue, "completed": true, "buildIdentity": buildIdentity, "provider": self.drainedProvider]) }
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
        do { try configureJournal?.record("failed", terminal: true, outcome: "failed", error: error) } catch { journalFailure(error) }
        output(["error": error.localizedDescription]); exit(1)
    }
    func run() {
        let arguments = CommandLine.arguments
        guard arguments.count >= 2 else { fail(NSError(domain: "Usage: status [after] | activate | configure config.json | stop | remove | deactivate", code: 1)) }
        let tracked = arguments[1] == "configure-operation"
        if tracked {
            guard arguments.count == 5 else { fail(NSError(domain: "CONFIGURE_OPERATION_ARGUMENTS_REQUIRED", code: 1)) }
            do {
                // Engine closes this gate only after the original process identity
                // is durable. EOF before a complete input cannot mutate preferences.
                let data = FileHandle.standardInput.readDataToEndOfFile()
                let configuration = try JSONDecoder().decode(CaptureConfiguration.self, from: data)
                try configuration.validate()
                configureJournal = try ConfigureJournal(path: arguments[2], operationID: arguments[3], hash: arguments[4], data: data, configuration: configuration)
                configureData = data
                stage("checking_preferences")
                cancelBeforeActivation()
            } catch { fail(error) }
        }
        let action = tracked ? "configure" : arguments[1]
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
            guard action == "configure", tracked || arguments.count == 3 else { self.fail(NSError(domain: "UNKNOWN_ACTION", code: 1)) }
            do {
                let data: Data
                if let prepared = self.configureData { data = prepared }
                else if arguments[2] == "-" { data = FileHandle.standardInput.readDataToEndOfFile() }
                else { data = try Data(contentsOf: URL(fileURLWithPath: arguments[2])) }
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
                self.cancelBeforeActivation()
                self.stage("saving_preferences")
                manager.saveToPreferences { error in
                    if let error { self.fail(error) }
                    self.stage("preferences_saved")
                    self.cancelBeforeActivation()
                    self.stage("loading_preferences")
                    manager.loadFromPreferences { error in
                        if let error { self.fail(error) }
                        self.cancelBeforeActivation()
                        self.stage("connecting")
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
