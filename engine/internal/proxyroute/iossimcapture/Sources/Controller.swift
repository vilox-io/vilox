import Foundation
import NetworkExtension
import SystemExtensions
import CryptoKit
import Darwin
import Security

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
    private var extensionReady: (() -> Void)?
    private var extensionReplacementAllowed = false
    // The OS registration URL is root-protected and is not an artifact-read
    // capability. Before configuration, prove registered metadata matches the
    // signed embedded expectation; live provider identity is proved separately.
    private func verifyExtensionMetadata(_ actual: OSSystemExtensionProperties) throws {
        guard actual.bundleIdentifier == providerID,
              let embedded = Bundle(url: Bundle.main.bundleURL.appendingPathComponent("Contents/Library/SystemExtensions/" + providerID + ".systemextension")),
              embedded.object(forInfoDictionaryKey: "ViloxBuildIdentity") as? String == buildIdentity,
              actual.bundleVersion == embedded.object(forInfoDictionaryKey: "CFBundleVersion") as? String else {
            throw NSError(domain: "PROVIDER_EXTENSION_UPDATE_REQUIRED", code: 1)
        }
        let expected = try validatedStaticCode(embedded.bundleURL)
        guard expected.identifier == providerID else {
            throw NSError(domain: "PROVIDER_EXTENSION_BUILD_MISMATCH", code: 1)
        }
    }
    private func requireCurrentExtension(_ ready: @escaping () -> Void) {
        extensionReady = ready
        let request = OSSystemExtensionRequest.propertiesRequest(forExtensionWithIdentifier: providerID, queue: .main)
        request.delegate = self
        OSSystemExtensionManager.shared.submitRequest(request)
    }
    private func verifyProviderIdentity(_ session: NETunnelProviderSession, configuration: CaptureConfiguration?, completion: @escaping () -> Void) {
        do {
            let message = try JSONSerialization.data(withJSONObject: ["action": "identity"])
            try session.sendProviderMessage(message) { response in
                guard let response, let actual = try? JSONSerialization.jsonObject(with: response) as? [String: Any],
                      actual["buildIdentity"] as? String == buildIdentity else {
                    self.fail(NSError(domain: "PROVIDER_BUILD_IDENTITY_UNCONFIRMED", code: 1))
                }
                if let configuration {
                    guard actual["sessionID"] as? String == configuration.sessionID,
                          actual["captureID"] as? String == configuration.captureID,
                          actual["generation"] as? String == configuration.generation else {
                        self.fail(NSError(domain: "PROVIDER_MESSAGE_OWNER_CHANGED", code: 1))
                    }
                }
                completion()
            }
        } catch { fail(error) }
    }
    func request(_ request: OSSystemExtensionRequest, foundProperties properties: [OSSystemExtensionProperties]) {
        if let ready = extensionReady {
            extensionReady = nil
            do {
                let enabled = properties.filter { $0.isEnabled }
                guard enabled.count == 1, let actual = enabled.first,
                      !actual.isAwaitingUserApproval else {
                    throw NSError(domain: "PROVIDER_EXTENSION_UPDATE_REQUIRED", code: 1)
                }
                try verifyExtensionMetadata(actual)
                cancelBeforeActivation()
                ready()
            } catch { fail(error) }
            return
        }
        let values: [[String: Any]] = properties.map {
            ["bundleID": $0.bundleIdentifier, "bundleVersion": $0.bundleVersion, "url": $0.url.path,
             "enabled": $0.isEnabled, "awaitingUserApproval": $0.isAwaitingUserApproval]
        }
        output(["buildIdentity": buildIdentity, "identityProof": "os_registration_metadata_only", "properties": values]); exit(0)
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
        var finishing = false
        let observed = {
            guard manager.connection.status == status, !finishing else { return }
            finishing = true
            if let observer = self.observer { NotificationCenter.default.removeObserver(observer); self.observer = nil }
            let complete: () -> Void = { self.completed(["status": status.rawValue, "completed": true, "buildIdentity": buildIdentity, "provider": self.drainedProvider]) }
            if status == .connected {
                guard let session = manager.connection as? NETunnelProviderSession,
                      let data = self.configureData, let configuration = try? JSONDecoder().decode(CaptureConfiguration.self, from: data) else {
                    self.fail(NSError(domain: "PROVIDER_CONFIGURATION_IDENTITY_UNAVAILABLE", code: 1))
                }
                self.verifyProviderIdentity(session, configuration: configuration, completion: complete)
            } else { complete() }
        }
        observer = NotificationCenter.default.addObserver(forName: .NEVPNStatusDidChange, object: manager.connection, queue: .main) { _ in
            observed()
            if manager.connection.status == .invalid { self.fail(NSError(domain: "PROVIDER_CONFIGURATION_INVALID", code: 1)) }
        }
        do { try operation() } catch { fail(error) }
        observed()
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
        // Only the explicit activation command may replace an already disabled
        // extension. Configure never activates/replaces an OS component.
        guard extensionReplacementAllowed, !existing.isEnabled else { return .cancel }
        do { try verifyExtensionMetadata(ext); return .replace }
        catch { return .cancel }
    }
    func fail(_ error: Error) -> Never {
        do { try configureJournal?.record("failed", terminal: true, outcome: "failed", error: error) } catch { journalFailure(error) }
        output(["error": error.localizedDescription]); exit(1)
    }
    func run() {
        let arguments = CommandLine.arguments
        guard arguments.count >= 2 else { fail(NSError(domain: "Usage: status [after highWatermark journalID] | drain/stop captureID generation after highWatermark journalID | activate | configure config.json | remove captureID generation | deactivate", code: 1)) }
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
        if action == "activate" {
            NETransparentProxyManager.loadAllFromPreferences { managers, error in
                if let error { self.fail(error) }
                let owned = (managers ?? []).filter { ($0.protocolConfiguration as? NETunnelProviderProtocol)?.providerBundleIdentifier == providerID }
                guard owned.allSatisfy({ !$0.isEnabled && ($0.connection.status == .disconnected || $0.connection.status == .invalid) }) else {
                    self.fail(NSError(domain: "PROVIDER_STOP_AND_DISABLE_BEFORE_EXTENSION_UPDATE", code: 1))
                }
                self.extensionReplacementAllowed = true
                let request = OSSystemExtensionRequest.activationRequest(forExtensionWithIdentifier: providerID, queue: .main)
                request.delegate = self
                OSSystemExtensionManager.shared.submitRequest(request)
            }
            return
        }
        if action == "deactivate" {
            let request = OSSystemExtensionRequest.deactivationRequest(forExtensionWithIdentifier: providerID, queue: .main)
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
            if action == "status" || action == "drain" || action == "stop" {
                guard let manager = existing else { output(["installedConfiguration": false, "buildIdentity": buildIdentity]); exit(0) }
                let base: [String: Any] = ["installedConfiguration": true, "enabled": manager.isEnabled, "status": manager.connection.status.rawValue, "buildIdentity": buildIdentity, "configuration": publicConfiguration]
                let offset = action == "status" ? 2 : 4
                guard (action == "status" && arguments.count == 2) || arguments.count == offset + 3,
                      action == "status" || (current?.captureID == arguments[2] && current?.generation == arguments[3]) else { self.fail(NSError(domain: "PROVIDER_MESSAGE_OWNER_CHANGED", code: 1)) }
                guard manager.connection.status == .connected, let session = manager.connection as? NETunnelProviderSession else {
                    if action == "stop" { self.wait(manager, for: .disconnected) { manager.connection.stopVPNTunnel() }; return }
                    output(base); exit(0)
                }
                guard let current,
                      let after = UInt64(arguments.count > offset ? arguments[offset] : "0"),
                      let high = UInt64(arguments.count > offset + 1 ? arguments[offset + 1] : "0") else { self.fail(NSError(domain: "PROVIDER_CURSOR_REQUIRED", code: 1)) }
                self.verifyProviderIdentity(session, configuration: current) {
                    do {
                        let request = try JSONSerialization.data(withJSONObject: [
                            "expectedBuildIdentity": buildIdentity,
                            "action": action == "drain" ? "drain" : "status", "after": after, "highWatermark": high,
                            "journalID": arguments.count > offset + 2 ? arguments[offset + 2] : "",
                            "sessionID": current.sessionID, "captureID": current.captureID, "generation": current.generation])
                        try session.sendProviderMessage(request) { response in
                            guard let response, let provider = try? JSONSerialization.jsonObject(with: response) as? [String: Any] else {
                                if action == "status" { output(base.merging(["providerReadback": "unavailable"], uniquingKeysWith: { _, new in new })); exit(0) }
                                self.fail(NSError(domain: "PROVIDER_DRAIN_UNCONFIRMED", code: 1))
                            }
                            guard provider["buildIdentity"] as? String == buildIdentity else {
                                self.fail(NSError(domain: "PROVIDER_BUILD_IDENTITY_UNCONFIRMED", code: 1))
                            }
                            if action == "stop" {
                                // Engine has durably consumed the frozen source before normal
                                // stop. A failed journal permits retirement with an explicit gap,
                                // never a claim that its unread tail was committed.
                                let lost = provider["eventsLost"] as? Bool == true
                                let sequence = (provider["sequence"] as? NSNumber)?.uint64Value
                                guard provider["drained"] as? Bool == true,
                                      provider["activeFlows"] as? Int == 0,
                                      lost || (sequence == after && sequence == high && (provider["committedAfter"] as? NSNumber)?.uint64Value == after && (provider["through"] as? NSNumber)?.uint64Value == after) else {
                                    self.fail(NSError(domain: "PROVIDER_DRAIN_UNCOMMITTED", code: 1))
                                }
                                self.drainedProvider = provider
                                self.wait(manager, for: .disconnected) { manager.connection.stopVPNTunnel() }
                                return
                            }
                            output(base.merging(["provider": provider], uniquingKeysWith: { _, new in new })); exit(0)
                        }
                    } catch { self.fail(error) }
                }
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
                let requested = try JSONDecoder().decode(CaptureConfiguration.self, from: data)
                try requested.validate()
                self.stage("preparing_executable_scope")
                self.cancelBeforeActivation()
                let configuration = try prepareExecutableScope(requested)
                self.cancelBeforeActivation()
                let preparedData = try JSONEncoder().encode(configuration)
                if let current, current.captureID != configuration.captureID { self.fail(NSError(domain: "PROVIDER_CONFIGURATION_OWNED_BY_ANOTHER_CAPTURE", code: 1)) }
                if let existing, existing.connection.status != .disconnected && existing.connection.status != .invalid { self.fail(NSError(domain: "PROVIDER_ALREADY_RUNNING_STOP_BEFORE_CONFIGURE", code: 1)) }
                self.configureData = data
                self.requireCurrentExtension {
                    let manager = existing ?? NETransparentProxyManager()
                    let proto = NETunnelProviderProtocol()
                    proto.providerBundleIdentifier = providerID
                    proto.serverAddress = "127.0.0.1"
                    proto.providerConfiguration = ["captureConfiguration": preparedData]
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
                }
            } catch { self.fail(error) }
        }
    }
}

// Disk access and signature verification belong to configure, before global NE
// diversion. A relaunch reuses these executable identities, never a PID list.
private func prepareExecutableScope(_ configuration: CaptureConfiguration) throws -> CaptureConfiguration {
    let fm = FileManager.default
    var executables: [CaptureExecutable] = []
    for target in configuration.targets {
        let applications = fm.homeDirectoryForCurrentUser.appendingPathComponent("Library/Developer/CoreSimulator/Devices")
            .appendingPathComponent(target.simulatorID).appendingPathComponent("data/Containers/Bundle/Application")
        let containers = try fm.contentsOfDirectory(at: applications, includingPropertiesForKeys: [.isDirectoryKey])
        var found = Set<String>()
        for container in containers {
            guard try container.resourceValues(forKeys: [.isDirectoryKey]).isDirectory == true else { continue }
            for app in try fm.contentsOfDirectory(at: container, includingPropertiesForKeys: [.isDirectoryKey]) where app.pathExtension == "app" {
                guard let bundle = Bundle(url: app), let appID = bundle.bundleIdentifier, target.appIDs.contains(appID) else { continue }
                guard found.insert(appID).inserted else { throw NSError(domain: "TARGET_APP_INSTALLATION_AMBIGUOUS", code: 1) }
                let outer = try validatedStaticCode(app)
                guard outer.identifier == appID else { throw NSError(domain: "TARGET_APP_SIGNING_ID_CHANGED", code: 1) }
                let appPath = app.resolvingSymlinksInPath().path + "/"
                var paths = Set([outer.executable.path])
                var enumerationError: Error?
                guard let files = fm.enumerator(at: app, includingPropertiesForKeys: [.isRegularFileKey, .isSymbolicLinkKey], errorHandler: { _, error in
                    enumerationError = error; return false
                }) else { throw NSError(domain: "TARGET_APP_EXECUTABLE_ENUMERATION_FAILED", code: 1) }
                for case let file as URL in files {
                    let values = try file.resourceValues(forKeys: [.isRegularFileKey, .isSymbolicLinkKey])
                    guard values.isRegularFile == true, values.isSymbolicLink != true,
                          fm.isExecutableFile(atPath: file.path) else { continue }
                    let handle = try FileHandle(forReadingFrom: file)
                    let header: Data
                    do { header = try handle.read(upToCount: 4) ?? Data(); try handle.close() }
                    catch { try? handle.close(); throw error }
                    // Mach-O / universal images only; scripts and ordinary resources
                    // do not have the native signed-executable identity NE reports.
                    let magic = Array(header)
                    if [[0xfe,0xed,0xfa,0xce],[0xce,0xfa,0xed,0xfe],[0xfe,0xed,0xfa,0xcf],[0xcf,0xfa,0xed,0xfe],
                        [0xca,0xfe,0xba,0xbe],[0xbe,0xba,0xfe,0xca],[0xca,0xfe,0xba,0xbf],[0xbf,0xba,0xfe,0xca]].contains(magic.map(Int.init)) {
                        paths.insert(file.resolvingSymlinksInPath().path)
                    }
                }
                if let enumerationError { throw enumerationError }
                for path in paths.sorted() {
                    guard path.hasPrefix(appPath) else { throw NSError(domain: "TARGET_EXECUTABLE_OUTSIDE_APP", code: 1) }
                    let identity = path == outer.executable.path ? outer : try validatedStaticCode(URL(fileURLWithPath: path))
                    guard identity.executable.path == path else { throw NSError(domain: "TARGET_EXECUTABLE_PATH_CHANGED", code: 1) }
                    executables.append(CaptureExecutable(simulatorID: target.simulatorID, appID: appID,
                        path: path, signingID: identity.identifier, codeHashes: identity.hashes))
                }
            }
        }
        guard found == Set(target.appIDs) else { throw NSError(domain: "TARGET_APP_INSTALLATION_NOT_FOUND", code: 1) }
    }
    let prepared = configuration.prepared(with: executables)
    try prepared.validatePreparedScope()
    return prepared
}

private func validatedStaticCode(_ url: URL) throws -> (identifier: String, executable: URL, hashes: [Data]) {
    var code: SecStaticCode?
    let created = SecStaticCodeCreateWithPath(url as CFURL, [], &code)
    guard created == errSecSuccess, let code else { throw NSError(domain: "TARGET_STATIC_CODE_CREATE", code: Int(created)) }
    let valid = SecStaticCodeCheckValidity(code, [], nil)
    guard valid == errSecSuccess else { throw NSError(domain: "TARGET_STATIC_CODE_INVALID", code: Int(valid)) }
    var raw: CFDictionary?
    let copied = SecCodeCopySigningInformation(code, [], &raw)
    guard copied == errSecSuccess, let info = raw as? [String: Any],
          let identifier = info[kSecCodeInfoIdentifier as String] as? String, !identifier.isEmpty,
          let executable = info[kSecCodeInfoMainExecutable as String] as? URL,
          let unique = info[kSecCodeInfoUnique as String] as? Data, !unique.isEmpty else {
        throw NSError(domain: "TARGET_STATIC_CODE_IDENTITY_UNAVAILABLE", code: Int(copied))
    }
    let hashes = (info[kSecCodeInfoCdHashes as String] as? [Data]) ?? [unique]
    return (identifier, executable.resolvingSymlinksInPath(), Array(Set(hashes + [unique])).sorted { $0.lexicographicallyPrecedes($1) })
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
