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
    init(path: String, operationID: String, hash: String, data: Data, request: CaptureRegistryRequest) throws {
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
                 "sessionID": request.sessionID, "captureID": request.captureID,
                 "generation": request.generation, "operationAction": request.action, "pid": getpid(), "terminal": false, "outcome": "pending"]
    }
    func record(_ stage: String, terminal: Bool = false, outcome: String = "pending", error: Error? = nil, result: [String: Any]? = nil) throws {
        if stage != "failed" { value["lastStage"] = stage }
        value["stage"] = stage; value["terminal"] = terminal; value["outcome"] = outcome
        if let error { let e = error as NSError; value["errorDomain"] = e.domain; value["errorCode"] = e.code }
        if let result { value["result"] = result }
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
    func connectionObserved(_ status: NEVPNStatus) throws {
        var history = value["connectionStatuses"] as? [Int] ?? []
        if history.last != status.rawValue { history.append(status.rawValue) }
        value["connectionStatuses"] = history
        value["connectionStatus"] = status.rawValue
        try record(value["stage"] as? String ?? "connecting")
    }
    func disconnectError(_ error: Error) throws {
        let error = error as NSError
        value["lastDisconnectErrorDomain"] = error.domain
        value["lastDisconnectErrorCode"] = error.code
        value["lastDisconnectErrorDescription"] = error.localizedDescription
        try record(value["stage"] as? String ?? "connecting")
    }
    func managerObserved(_ manager: NETransparentProxyManager, persisted: Bool) throws {
        value["managerClass"] = NSStringFromClass(type(of: manager))
        value["transparentPersistentTypeVerified"] = persisted
        try record(value["stage"] as? String ?? "preparing_preferences")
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
    func cancellationObserved(saved: Bool, startAttempted: Bool, messageAttempted: Bool, created: Bool?) throws {
        if value["cancellationObservedStage"] == nil { value["cancellationObservedStage"] = value["stage"] }
        value["cancellationSaveCompleted"] = saved
        value["cancellationStartAttempted"] = startAttempted
        value["cancellationProviderMessageAttempted"] = messageAttempted
        if let created { value["cancellationManagerCreated"] = created }
        try record(value["stage"] as? String ?? "checking_preferences")
    }
    func cancellationCleanup(_ result: String, manager: NETransparentProxyManager?) throws {
        value["cancellationCleanup"] = result
        if let manager {
            value["cancellationConfigurationPresent"] = true
            value["cancellationEnabled"] = manager.isEnabled
            value["cancellationConnectionStatus"] = manager.connection.status.rawValue
        } else {
            value.removeValue(forKey: "cancellationEnabled")
            value.removeValue(forKey: "cancellationConnectionStatus")
            if result == "removed_original_new_configuration" { value["cancellationConfigurationPresent"] = false }
        }
        try record(value["stage"] as? String ?? "checking_preferences")
    }
}

private struct BootstrapPriorConfiguration {
    let proto: NETunnelProviderProtocol
    let enabled: Bool
    let onDemand: Bool
    let rules: [NEOnDemandRule]?
    let description: String?

    init(_ manager: NETransparentProxyManager) throws {
        guard let original = manager.protocolConfiguration as? NETunnelProviderProtocol,
              let copy = original.copy() as? NETunnelProviderProtocol,
              let configuration = original.providerConfiguration else { throw NSError(domain: "REGISTRY_CONFIGURATION_CHANGED", code: 1) }
        copy.providerConfiguration = try configuration.mapValues { value in
            guard let data = value as? Data else { throw NSError(domain: "REGISTRY_CONFIGURATION_CHANGED", code: 1) }
            return data.withUnsafeBytes { Data($0) }
        }
        proto = copy
        enabled = manager.isEnabled
        onDemand = manager.isOnDemandEnabled
        // verifyInactive has established that this value array has no rules.
        rules = manager.onDemandRules
        description = manager.localizedDescription
    }
    func matches(_ manager: NETransparentProxyManager) -> Bool {
        guard let actual = manager.protocolConfiguration as? NETunnelProviderProtocol,
              let configuration = actual.providerConfiguration, let expected = proto.providerConfiguration else { return false }
        return actual.providerBundleIdentifier == proto.providerBundleIdentifier && actual.serverAddress == proto.serverAddress &&
            NSDictionary(dictionary: configuration).isEqual(to: expected) && manager.isEnabled == enabled &&
            manager.isOnDemandEnabled == onDemand && (manager.onDemandRules?.isEmpty ?? true) && manager.localizedDescription == description
    }
}

private final class BootstrapCancellation {
    let configuration: Data
    let prior: BootstrapPriorConfiguration?
    var saveCompleted = false
    var startAttempted = false
    var messageAttempted = false
    var cleaning = false
    init(configuration: Data, prior: BootstrapPriorConfiguration?) {
        self.configuration = configuration
        self.prior = prior
    }
}

final class Controller: NSObject, OSSystemExtensionRequestDelegate {
    private var configureJournal: ConfigureJournal?
    private var observer: NSObjectProtocol?
    private var extensionReady: (() -> Void)?
    private var extensionReplacementRequest: OSSystemExtensionRequest?
    private var bootstrapCancellation: BootstrapCancellation?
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
                if cancelBeforeActivation() { return }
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
        do { try configureJournal?.record("completed", terminal: true, outcome: "completed", result: value) } catch { journalFailure(error) }
        output(value); exit(0)
    }
    private func finishCancellation(_ cleanup: String, manager: NETransparentProxyManager? = nil) -> Never {
        do {
            try configureJournal?.cancellationCleanup(cleanup, manager: manager)
            try configureJournal?.record("cancelled", terminal: true, outcome: "cancelled")
        } catch { journalFailure(error) }
        output(["completed": true, "result": "configure_cancelled", "buildIdentity": buildIdentity]); exit(0)
    }
    // True also covers asynchronous rollback: callers must not continue to start
    // or dispatch while its stop/save/readback callbacks are outstanding.
    private func cancelBeforeActivation() -> Bool {
        do {
            if try configureJournal?.cancellationRequested() == true {
                let bootstrap = bootstrapCancellation
                // Once IPC was attempted, only its original result and the
                // ordinary entry close may decide ownership and completion.
                if bootstrap?.messageAttempted == true { return false }
                try configureJournal?.cancellationObserved(saved: bootstrap?.saveCompleted ?? false,
                    startAttempted: bootstrap?.startAttempted ?? false, messageAttempted: false, created: bootstrap.map { $0.prior == nil })
                guard let bootstrap else { finishCancellation("before_save") }
                if !bootstrap.cleaning {
                    bootstrap.cleaning = true
                    rollbackBootstrap(bootstrap)
                }
                return true
            }
        } catch { journalFailure(error) }
        return false
    }
    private func wait(_ manager: NETransparentProxyManager, for status: NEVPNStatus, operation: @escaping () throws -> Void, ready: @escaping () -> Void) {
        var finishing = false
        var transitionObserved = false
        var readingDisconnectError = false
        let observed = {
            let actual = manager.connection.status
            do { try self.configureJournal?.connectionObserved(actual) } catch { self.journalFailure(error) }
            if actual == .connecting || actual == .reasserting || actual == .disconnecting { transitionObserved = true }
            if actual == .invalid && status == .connected { self.fail(NSError(domain: "PROVIDER_CONFIGURATION_INVALID", code: 1)) }
            if status == .connected && actual == .disconnected && transitionObserved && !readingDisconnectError {
                readingDisconnectError = true
                manager.connection.fetchLastDisconnectError { error in
                    if let error { self.fail(error) }
                    self.fail(NSError(domain: "PROVIDER_DISCONNECTED_BEFORE_CONNECTED", code: 1))
                }
                return
            }
            guard actual == status, !finishing else { return }
            finishing = true
            if let observer = self.observer { NotificationCenter.default.removeObserver(observer); self.observer = nil }
            ready()
        }
        observer = NotificationCenter.default.addObserver(forName: .NEVPNStatusDidChange, object: manager.connection, queue: .main) { _ in observed() }
        do { try operation() } catch { fail(error) }
        observed()
        DispatchQueue.main.asyncAfter(deadline: .now() + 30) {
            if !finishing { self.fail(NSError(domain: "PROVIDER_TRANSITION_UNCONFIRMED", code: 1)) }
        }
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
        // Explicit activation has checked the owned NE configurations are idle.
        // An enabled extension registration is not a running NE configuration.
        guard extensionReplacementRequest === request else { return .cancel }
        extensionReplacementRequest = nil
        do { try verifyExtensionMetadata(ext); return .replace }
        catch { return .cancel }
    }
    func fail(_ error: Error) -> Never {
        do { try configureJournal?.record("failed", terminal: true, outcome: "failed", error: error) } catch { journalFailure(error) }
        output(["error": error.localizedDescription]); exit(1)
    }
    func run(arguments: [String]) {
        guard arguments.count >= 2 else { fail(NSError(domain: "CAPTURE_ACTION_REQUIRED", code: 1)) }
        let action = arguments[1]
        if action == "activation-status" {
            let request = OSSystemExtensionRequest.propertiesRequest(forExtensionWithIdentifier: providerID, queue: .main)
            request.delegate = self
            OSSystemExtensionManager.shared.submitRequest(request)
            return
        }
        var registryRequest: CaptureRegistryRequest?
        if action == "registry-operation" || action == "registry-read" {
            do {
                let data = FileHandle.standardInput.readDataToEndOfFile()
                let request = try JSONDecoder().decode(CaptureRegistryRequest.self, from: data)
                try request.validate()
                if action == "registry-operation" {
                    guard arguments.count == 5, !request.readOnly, request.operationID == arguments[3] else { throw NSError(domain: "REGISTRY_WRITER_ARGUMENTS_REQUIRED", code: 1) }
                    configureJournal = try ConfigureJournal(path: arguments[2], operationID: arguments[3], hash: arguments[4], data: data, request: request)
                    stage("checking_preferences")
                    if cancelBeforeActivation() { return }
                } else { guard arguments.count == 2, request.readOnly else { throw NSError(domain: "REGISTRY_READ_ONLY_ACTION_REQUIRED", code: 1) } }
                registryRequest = request
            } catch { fail(error) }
        }
        requireNoConflictingConfiguration {
            if let request = registryRequest { self.runRegistry(request) }
            else { self.runAdministrativeAction(action) }
        }
    }

    // A different provider kind is never adopted as a transparent configuration.
    // These loaders have independent inventories; no cross-loader count equality.
    private func nonTransparentOwned(_ manager: NEVPNManager) -> Bool {
        (manager.protocolConfiguration as? NETunnelProviderProtocol)?.providerBundleIdentifier == providerID &&
            !(manager is NETransparentProxyManager)
    }

    private func requireNoConflictingConfiguration(_ proceed: @escaping () -> Void) {
        NETunnelProviderManager.loadAllFromPreferences { managers, error in
            if let error { self.fail(error) }
            guard !(managers ?? []).contains(where: { self.nonTransparentOwned($0) }) else {
                self.fail(NSError(domain: "PROVIDER_NONTRANSPARENT_CONFIGURATION_PRESENT", code: 1))
            }
            NEAppProxyProviderManager.loadAllFromPreferences { managers, error in
                if let error { self.fail(error) }
                guard !(managers ?? []).contains(where: { self.nonTransparentOwned($0) }) else {
                    self.fail(NSError(domain: "PROVIDER_NONTRANSPARENT_CONFIGURATION_PRESENT", code: 1))
                }
                proceed()
            }
        }
    }

    private func managementProtocol(_ manager: NETransparentProxyManager) throws -> NETunnelProviderProtocol {
        guard let proto = manager.protocolConfiguration as? NETunnelProviderProtocol,
              proto.providerBundleIdentifier == providerID, proto.serverAddress == "127.0.0.1",
              !manager.isOnDemandEnabled, manager.onDemandRules?.isEmpty ?? true,
              let data = proto.providerConfiguration?["captureManagement"] as? Data,
              try JSONDecoder().decode(CaptureManagementConfiguration.self, from: data).valid else {
            throw NSError(domain: "REGISTRY_CONFIGURATION_IDENTITY_UNAVAILABLE", code: 1)
        }
        return proto
    }
    private func verifyRegistry(_ manager: NETransparentProxyManager) throws -> CaptureRegistryConfiguration {
        let proto = try managementProtocol(manager)
        guard Set(proto.providerConfiguration?.keys.map { $0 } ?? []) == Set(["captureManagement", "captureRegistry"]),
              let data = proto.providerConfiguration?["captureRegistry"] as? Data else { throw NSError(domain: "REGISTRY_CONFIGURATION_IDENTITY_UNAVAILABLE", code: 1) }
        let configuration = try JSONDecoder().decode(CaptureRegistryConfiguration.self, from: data)
        guard configuration.valid, configuration.hostBoot == (try captureHostBoot()) else { throw NSError(domain: "REGISTRY_CONFIGURATION_CHANGED", code: 1) }
        return configuration
    }
    private func verifyInactive(_ manager: NETransparentProxyManager) throws -> CaptureRetiredRegistry {
        let proto = try managementProtocol(manager)
        guard !manager.isEnabled, manager.connection.status == .disconnected || manager.connection.status == .invalid,
              Set(proto.providerConfiguration?.keys.map { $0 } ?? []) == Set(["captureManagement", "captureRetiredRegistry"]),
              let data = proto.providerConfiguration?["captureRetiredRegistry"] as? Data else {
            throw NSError(domain: "PROVIDER_STOP_AND_DISABLE_BEFORE_EXTENSION_UPDATE", code: 1)
        }
        let retired = try JSONDecoder().decode(CaptureRetiredRegistry.self, from: data)
        guard retired.valid else { throw NSError(domain: "REGISTRY_CONFIGURATION_CHANGED", code: 1) }
        return retired
    }
    private func loadBootstrapOwner(_ bootstrap: BootstrapCancellation, _ ready: @escaping (NETransparentProxyManager) -> Void) {
        stage("loading_preferences")
        NETransparentProxyManager.loadAllFromPreferences { managers, error in
            if let error { self.fail(error) }
            let owned = (managers ?? []).filter { ($0.protocolConfiguration as? NETunnelProviderProtocol)?.providerBundleIdentifier == providerID }
            guard owned.count == 1, let manager = owned.first, !bootstrap.messageAttempted,
                  (manager.protocolConfiguration as? NETunnelProviderProtocol)?.providerConfiguration?["captureRegistry"] as? Data == bootstrap.configuration else {
                self.fail(NSError(domain: "REGISTRY_CONFIGURATION_CHANGED", code: 1))
            }
            do { let _ = try self.verifyRegistry(manager) } catch { self.fail(error) }
            ready(manager)
        }
    }
    private func rollbackBootstrap(_ bootstrap: BootstrapCancellation) {
        // No cancellation callback is installed on an in-flight NE save. This
        // path is reachable only after its original successful save/readback.
        guard bootstrap.saveCompleted else { fail(NSError(domain: "REGISTRY_PERSISTENT_READBACK_UNCONFIRMED", code: 1)) }
        loadBootstrapOwner(bootstrap) { manager in
            do { try self.configureJournal?.cancellationCleanup("rollback_owned_bootstrap", manager: manager) }
            catch { self.journalFailure(error) }
            if bootstrap.startAttempted {
                self.stage("disconnecting")
                self.wait(manager, for: .disconnected, operation: { manager.connection.stopVPNTunnel() }) {
                    self.restoreBootstrapPreferences(bootstrap)
                }
            } else {
                guard manager.connection.status == .disconnected || manager.connection.status == .invalid else {
                    self.fail(NSError(domain: "PROVIDER_TRANSITION_UNCONFIRMED", code: 1))
                }
                self.restoreBootstrapPreferences(bootstrap)
            }
        }
    }
    private func restoreBootstrapPreferences(_ bootstrap: BootstrapCancellation) {
        // Rebind the exact saved tuple after stopping; never mutate by providerID
        // alone or reuse a pre-stop observation as authority to delete/restore.
        loadBootstrapOwner(bootstrap) { manager in
            guard manager.connection.status == .disconnected || !bootstrap.startAttempted && manager.connection.status == .invalid else {
                self.fail(NSError(domain: "PROVIDER_TRANSITION_UNCONFIRMED", code: 1))
            }
            if let prior = bootstrap.prior {
                manager.protocolConfiguration = prior.proto
                manager.isEnabled = prior.enabled
                manager.isOnDemandEnabled = prior.onDemand
                manager.onDemandRules = prior.rules
                manager.localizedDescription = prior.description
                self.stage("disabling_preferences")
                manager.saveToPreferences { error in
                    if let error { self.fail(error) }
                    self.stage("loading_preferences")
                    NETransparentProxyManager.loadAllFromPreferences { managers, error in
                        if let error { self.fail(error) }
                        let owned = (managers ?? []).filter { ($0.protocolConfiguration as? NETunnelProviderProtocol)?.providerBundleIdentifier == providerID }
                        guard owned.count == 1, let restored = owned.first, prior.matches(restored) else {
                            self.fail(NSError(domain: "REGISTRY_PERSISTENT_READBACK_UNCONFIRMED", code: 1))
                        }
                        do { let _ = try self.verifyInactive(restored) } catch { self.fail(error) }
                        self.finishCancellation("restored_prior_inert_configuration", manager: restored)
                    }
                }
            } else {
                self.stage("removing_preferences")
                manager.removeFromPreferences { error in
                    if let error { self.fail(error) }
                    self.stage("loading_preferences")
                    NETransparentProxyManager.loadAllFromPreferences { managers, error in
                        if let error { self.fail(error) }
                        guard !(managers ?? []).contains(where: { ($0.protocolConfiguration as? NETunnelProviderProtocol)?.providerBundleIdentifier == providerID }) else {
                            self.fail(NSError(domain: "REGISTRY_REMOVAL_UNCONFIRMED", code: 1))
                        }
                        self.finishCancellation("removed_original_new_configuration")
                    }
                }
            }
        }
    }
    private func configurationStatus(_ manager: NETransparentProxyManager?) throws -> [String: Any] {
        var value: [String: Any] = ["installedConfiguration": manager != nil, "buildIdentity": buildIdentity,
                                  "routingMethod": "transparent", "sourceScopeVerified": true]
        guard let manager else { return value }
        value["enabled"] = manager.isEnabled
        value["status"] = manager.connection.status.rawValue
        if (manager.protocolConfiguration as? NETunnelProviderProtocol)?.providerConfiguration?["captureRetiredRegistry"] != nil {
            let retired = try verifyInactive(manager)
            let data = try captureEncode(retired)
            value["configurationState"] = "inactive"
            value["retiredRegistry"] = try JSONSerialization.jsonObject(with: data)
            value["managementConfigurationHash"] = SHA256.hash(data: data).map { String(format: "%02x", $0) }.joined()
        } else {
            let _ = try verifyRegistry(manager)
            value["configurationState"] = "active"
        }
        return value
    }
    private func runAdministrativeAction(_ action: String) {
        if action == "activate" {
            NETransparentProxyManager.loadAllFromPreferences { managers, error in
                if let error { self.fail(error) }
                let owned = (managers ?? []).filter { ($0.protocolConfiguration as? NETunnelProviderProtocol)?.providerBundleIdentifier == providerID }
                guard owned.count <= 1 else { self.fail(NSError(domain: "DUPLICATE_PROVIDER_CONFIGURATIONS", code: 1)) }
                do { for manager in owned { let _ = try self.verifyInactive(manager) } } catch { self.fail(error) }
                let request = OSSystemExtensionRequest.activationRequest(forExtensionWithIdentifier: providerID, queue: .main)
                self.extensionReplacementRequest = request
                request.delegate = self
                OSSystemExtensionManager.shared.submitRequest(request)
            }
            return
        }
        if action == "deactivate" {
            NETransparentProxyManager.loadAllFromPreferences { managers, error in
                if let error { self.fail(error) }
                let owned = (managers ?? []).filter { ($0.protocolConfiguration as? NETunnelProviderProtocol)?.providerBundleIdentifier == providerID }
                guard owned.count <= 1 else { self.fail(NSError(domain: "DUPLICATE_PROVIDER_CONFIGURATIONS", code: 1)) }
                let deactivate = {
                    let request = OSSystemExtensionRequest.deactivationRequest(forExtensionWithIdentifier: providerID, queue: .main)
                    request.delegate = self
                    OSSystemExtensionManager.shared.submitRequest(request)
                }
                guard let manager = owned.first else { deactivate(); return }
                do { let _ = try self.verifyInactive(manager) } catch { self.fail(error) }
                manager.removeFromPreferences { error in
                    if let error { self.fail(error) }
                    NETransparentProxyManager.loadAllFromPreferences { managers, error in
                        if let error { self.fail(error) }
                        guard !(managers ?? []).contains(where: { ($0.protocolConfiguration as? NETunnelProviderProtocol)?.providerBundleIdentifier == providerID }) else {
                            self.fail(NSError(domain: "REGISTRY_REMOVAL_UNCONFIRMED", code: 1))
                        }
                        deactivate()
                    }
                }
            }
            return
        }
        guard action == "status" else { fail(NSError(domain: "UNKNOWN_ACTION", code: 1)) }
        NETransparentProxyManager.loadAllFromPreferences { managers, error in
            if let error { self.fail(error) }
            let owned = (managers ?? []).filter { ($0.protocolConfiguration as? NETunnelProviderProtocol)?.providerBundleIdentifier == providerID }
            guard owned.count <= 1 else { self.fail(NSError(domain: "DUPLICATE_PROVIDER_CONFIGURATIONS", code: 1)) }
            // Preferences presence is distinct from active capture and entry drain.
            do { output(try self.configurationStatus(owned.first)) } catch { self.fail(error) }
            exit(0)
        }
    }
    private func runRegistry(_ original: CaptureRegistryRequest) {

        NETransparentProxyManager.loadAllFromPreferences { managers, error in
            if let error { self.fail(error) }
            let owned = (managers ?? []).filter { ($0.protocolConfiguration as? NETunnelProviderProtocol)?.providerBundleIdentifier == providerID }
            guard owned.count <= 1 else { self.fail(NSError(domain: "DUPLICATE_PROVIDER_CONFIGURATIONS", code: 1)) }
            if original.bootstrap {
                self.bootstrapRegistry(original, manager: owned.first)
                return
            }
            guard let manager = owned.first else { self.fail(NSError(domain: "REGISTRY_PROVIDER_ABSENCE_NOT_ENTRY_PROOF", code: 1)) }
            do {
                let saved = try self.verifyRegistry(manager)
                guard saved.registryID == original.registry.registryID, saved.registryEpoch == original.registry.registryEpoch,
                      saved.hostBoot == (try captureHostBoot()), manager.isEnabled, manager.connection.status == .connected else {
                    throw NSError(domain: "REGISTRY_PROVIDER_NOT_RUNNING", code: 1)
                }
                self.prepareAndDispatch(original, manager: manager)
            } catch { self.fail(error) }
        }
    }
    private func bootstrapRegistry(_ request: CaptureRegistryRequest, manager existing: NETransparentProxyManager?) {
        requireCurrentExtension {
            self.bootstrapRegistryWithCurrentExtension(request, manager: existing, canRecoverStale: true)
        }
    }

    // A previous local Engine lifetime can leave a connected, empty provider
    // registration after its state root is reset. A bootstrap request has no
    // Engine registry members yet, so an active registration cannot belong to
    // this lifetime. Retire it only after the provider itself proves entryCount
    // zero, then install the current bootstrap configuration. Non-empty or
    // unreadable registries remain untouched.
    private func bootstrapRegistryWithCurrentExtension(
        _ request: CaptureRegistryRequest,
        manager existing: NETransparentProxyManager?,
        canRecoverStale: Bool
    ) {
        do {
            if let manager = existing {
                do {
                    let _ = try verifyInactive(manager)
                } catch let error as NSError
                    where canRecoverStale && error.domain == "PROVIDER_STOP_AND_DISABLE_BEFORE_EXTENSION_UPDATE" {
                    retireEmptyBootstrapRegistry(request, manager: manager) {
                        self.bootstrapRegistryWithCurrentExtension(request, manager: manager, canRecoverStale: false)
                    }
                    return
                }
            }
            try installBootstrapRegistry(request, existing: existing)
        } catch { fail(error) }
    }

    private func installBootstrapRegistry(_ request: CaptureRegistryRequest, existing: NETransparentProxyManager?) throws {
        if cancelBeforeActivation() { return }
        let configuration = CaptureRegistryConfiguration(registryID: request.registry.registryID, registryEpoch: request.registry.registryEpoch,
            hostBoot: try captureHostBoot(), componentIdentity: buildIdentity)
        let data = try captureEncode(configuration)
        let manager = existing ?? NETransparentProxyManager()
        let prior = try existing.map { try BootstrapPriorConfiguration($0) }
        let cancellation = BootstrapCancellation(configuration: data, prior: prior)
        bootstrapCancellation = cancellation
        let proto = NETunnelProviderProtocol()
        proto.providerBundleIdentifier = providerID
        proto.serverAddress = "127.0.0.1"
        let management = CaptureManagementConfiguration(ownerBundleID: "dev.vilox.studio", providerBundleID: providerID)
        proto.providerConfiguration = ["captureManagement": try captureEncode(management), "captureRegistry": data]
        manager.protocolConfiguration = proto
        manager.localizedDescription = captureDescription
        manager.isEnabled = true
        manager.isOnDemandEnabled = false
        manager.onDemandRules = nil
        try configureJournal?.managerObserved(manager, persisted: false)
        stage("saving_preferences")
        manager.saveToPreferences { error in
            if let error { self.fail(error) }
            cancellation.saveCompleted = true
            self.stage("preferences_saved")
            self.stage("loading_preferences")
            NETransparentProxyManager.loadAllFromPreferences { managers, error in
                if let error { self.fail(error) }
                let owned = (managers ?? []).filter { ($0.protocolConfiguration as? NETunnelProviderProtocol)?.providerBundleIdentifier == providerID }
                guard owned.count == 1, let saved = owned.first, saved.isEnabled,
                      (saved.protocolConfiguration as? NETunnelProviderProtocol)?.providerConfiguration?["captureRegistry"] as? Data == data else { self.fail(NSError(domain: "REGISTRY_PERSISTENT_READBACK_UNCONFIRMED", code: 1)) }
                do { let _ = try self.verifyRegistry(saved); try self.configureJournal?.managerObserved(saved, persisted: true) }
                catch { self.fail(error) }
                self.stage("transparent_type_and_scope_readback")
                if self.cancelBeforeActivation() { return }
                self.stage("connecting")
                self.wait(saved, for: .connected, operation: {
                    cancellation.startAttempted = true
                    try saved.connection.startVPNTunnel()
                }) {
                    self.prepareAndDispatch(request, manager: saved)
                }
            }
        }
    }

    private func retireEmptyBootstrapRegistry(
        _ bootstrap: CaptureRegistryRequest,
        manager: NETransparentProxyManager,
        completion: @escaping () -> Void
    ) {
        do {
            let configuration = try verifyRegistry(manager)
            guard manager.isEnabled, manager.connection.status == .connected,
                  let session = manager.connection as? NETunnelProviderSession else {
                throw NSError(domain: "PROVIDER_STALE_TOOLKIT_UNCONFIRMED", code: 1)
            }
            let identity = CaptureRegistryIdentity(
                registryID: configuration.registryID,
                registryEpoch: configuration.registryEpoch,
                providerEpoch: "",
                registryRevision: 0)
            let statusRequest = CaptureRegistryRequest(
                action: "status", operationID: "", registry: identity, configuration: nil,
                sessionID: "", captureID: "", generation: "", configurationHash: "",
                after: 0, highWatermark: 0, journalID: "", bootstrap: false, checkpoint: nil)
            stage("reading_stale_registry")
            try session.sendProviderMessage(try captureEncode(statusRequest)) { response in
                do {
                    guard let response,
                          let value = try JSONSerialization.jsonObject(with: response) as? [String: Any],
                          value["buildIdentity"] as? String == buildIdentity,
                          value["entryCount"] as? Int == 0,
                          let registryValue = value["registry"],
                          let current = try? JSONDecoder().decode(
                            CaptureRegistryIdentity.self,
                            from: JSONSerialization.data(withJSONObject: registryValue)),
                          current.sameRegistry(identity),
                          !current.providerEpoch.isEmpty else {
                        throw NSError(domain: "PROVIDER_STALE_REGISTRY_NOT_EMPTY", code: 1)
                    }
                    let operationID = "host_capture_shutdown_" + UUID().uuidString.replacingOccurrences(of: "-", with: "")
                    let shutdown = CaptureRegistryRequest(
                        action: "shutdown", operationID: operationID, registry: current,
                        configuration: nil, sessionID: "", captureID: "", generation: "",
                        configurationHash: "", after: 0, highWatermark: 0,
                        journalID: "", bootstrap: false, checkpoint: nil)
                    self.stage("retiring_stale_empty_registry")
                    try session.sendProviderMessage(try captureEncode(shutdown)) { response in
                        do {
                            guard let response,
                                  var result = try JSONSerialization.jsonObject(with: response) as? [String: Any],
                                  result["buildIdentity"] as? String == buildIdentity,
                                  result["operationID"] as? String == operationID,
                                  result["operationAction"] as? String == "shutdown",
                                  result["operationState"] as? String == "completed" else {
                                throw NSError(domain: "PROVIDER_STALE_REGISTRY_SHUTDOWN_UNCONFIRMED", code: 1)
                            }
                            result["requestedBootstrapRegistry"] = [
                                "registryID": bootstrap.registry.registryID,
                                "registryEpoch": bootstrap.registry.registryEpoch,
                            ]
                            self.finishShutdown(shutdown, manager: manager, result: result) { _ in
                                self.stage("stale_registry_retired")
                                completion()
                            }
                        } catch { self.fail(error) }
                    }
                } catch { self.fail(error) }
            }
        } catch { fail(error) }
    }
    private func prepareAndDispatch(_ request: CaptureRegistryRequest, manager: NETransparentProxyManager) {
        do {
            var prepared = request
            if let configuration = request.configuration {
                stage("preparing_executable_scope")
                let enginePID = getppid()
                let enginePath = try captureProcessPath(enginePID)
                let scope = try prepareExecutableScope(configuration)
                guard let hostPath = Bundle.main.executableURL?.resolvingSymlinksInPath().path,
                      let providerBundle = Bundle(url: Bundle.main.bundleURL.appendingPathComponent("Contents/Library/SystemExtensions/" + providerID + ".systemextension")),
                      let providerPath = providerBundle.executableURL?.resolvingSymlinksInPath().path,
                      getppid() == enginePID, try captureProcessPath(enginePID) == enginePath,
                      scope.executableScope!.allSatisfy({ ![hostPath, providerPath, enginePath].contains($0.path) }) else {
                    throw NSError(domain: "REGISTRY_CONTROL_PROCESS_CANNOT_BE_CAPTURE_TARGET", code: 1)
                }
                prepared = request.prepared(scope)
            }
            if cancelBeforeActivation() { return }
            stage("dispatching_registry_operation")
            guard let session = manager.connection as? NETunnelProviderSession else { throw NSError(domain: "REGISTRY_SESSION_REQUIRED", code: 1) }
            let data = try captureEncode(prepared)
            bootstrapCancellation?.messageAttempted = true
            try session.sendProviderMessage(data) { response in
                guard let response, var result = try? JSONSerialization.jsonObject(with: response) as? [String: Any],
                      result["buildIdentity"] as? String == buildIdentity,
                      let registryObject = result["registry"], let registryData = try? JSONSerialization.data(withJSONObject: registryObject),
                      let actual = try? JSONDecoder().decode(CaptureRegistryIdentity.self, from: registryData),
                      actual.sameRegistry(request.registry), request.registry.providerEpoch.isEmpty || actual.providerEpoch == request.registry.providerEpoch else {
                    self.fail(NSError(domain: "REGISTRY_OPERATION_READBACK_UNCONFIRMED", code: 1))
                }
                if let error = result["errorCode"] as? String { self.fail(NSError(domain: error, code: 1)) }
                if let checkpoint = request.checkpoint {
                    guard let actual = result["checkpoint"] as? [String: Any],
                          actual["contract"] as? String == captureCheckpointContract,
                          actual["checkpointID"] as? String == checkpoint.checkpointID,
                          result["configurationHash"] as? String == request.configurationHash,
                          let configuration = result["configuration"] as? [String: Any],
                          configuration["sessionID"] as? String == request.sessionID,
                          configuration["captureID"] as? String == request.captureID,
                          configuration["generation"] as? String == request.generation else {
                        self.fail(NSError(domain: "CHECKPOINT_OPERATION_READBACK_UNCONFIRMED", code: 1))
                    }
                }
                result["enabled"] = manager.isEnabled
                result["status"] = manager.connection.status.rawValue
                if request.readOnly { output(result); exit(0) }
                guard result["operationID"] as? String == request.operationID,
                      result["operationAction"] as? String == request.action, result["operationState"] as? String == "completed" else {
                    self.fail(NSError(domain: "REGISTRY_OPERATION_TERMINAL_UNCONFIRMED", code: 1))
                }
                if request.action == "shutdown" {
                    self.finishShutdown(request, manager: manager, result: result) { self.completed($0) }
                }
                else { self.completed(result) }
            }
        } catch { fail(error) }
    }
    private func finishShutdown(
        _ request: CaptureRegistryRequest,
        manager: NETransparentProxyManager,
        result: [String: Any],
        completion: @escaping ([String: Any]) -> Void
    ) {
        guard result["shutdownReady"] as? Bool == true, result["entryCount"] as? Int == 0 else { fail(NSError(domain: "REGISTRY_ENTRIES_STILL_OWNED", code: 1)) }
        stage("disconnecting")
        wait(manager, for: .disconnected, operation: { manager.connection.stopVPNTunnel() }) {
            do {
                let configuration = try self.verifyRegistry(manager)
                guard let registryValue = result["registry"] else { throw NSError(domain: "REGISTRY_CONFIGURATION_CHANGED", code: 1) }
                let identity = try JSONDecoder().decode(CaptureRegistryIdentity.self, from: JSONSerialization.data(withJSONObject: registryValue))
                let retired = CaptureRetiredRegistry(configuration: configuration, registry: identity, operationID: request.operationID)
                guard retired.valid, identity.sameRegistry(request.registry), identity.providerEpoch == request.registry.providerEpoch else {
                    throw NSError(domain: "REGISTRY_CONFIGURATION_CHANGED", code: 1)
                }
                let proto = try self.managementProtocol(manager)
                proto.providerConfiguration = ["captureManagement": proto.providerConfiguration!["captureManagement"]!,
                                               "captureRetiredRegistry": try captureEncode(retired)]
                manager.protocolConfiguration = proto
                manager.isEnabled = false
                self.stage("disabling_preferences")
            } catch { self.fail(error) }
            manager.saveToPreferences { error in
                if let error { self.fail(error) }
                NETransparentProxyManager.loadAllFromPreferences { managers, error in
                    if let error { self.fail(error) }
                    let owned = (managers ?? []).filter { ($0.protocolConfiguration as? NETunnelProviderProtocol)?.providerBundleIdentifier == providerID }
                    guard owned.count == 1, let saved = owned.first,
                          (saved.protocolConfiguration as? NETunnelProviderProtocol)?.providerConfiguration?["captureRetiredRegistry"] as? Data ==
                          (manager.protocolConfiguration as? NETunnelProviderProtocol)?.providerConfiguration?["captureRetiredRegistry"] as? Data else {
                        self.fail(NSError(domain: "REGISTRY_PERSISTENT_READBACK_UNCONFIRMED", code: 1))
                    }
                    do {
                        var final = result.merging(try self.configurationStatus(saved), uniquingKeysWith: { _, new in new })
                        final["shutdownReady"] = false
                        final.removeValue(forKey: "provider")
                        completion(final)
                    } catch { self.fail(error) }
                }
            }
        }
    }

}

// Disk access and signature verification belong to configure, before global NE
// diversion. A relaunch reuses these executable identities, never a PID list.
private func prepareExecutableScope(_ configuration: CaptureConfiguration) throws -> CaptureConfiguration {
    let fm = FileManager.default
    var executables: [CaptureExecutable] = []
    for target in configuration.targets where target.kind == "vm" {
        executables.append(try prepareVMExecutable(target))
    }
    for target in configuration.targets where target.kind == "apps" {
        let simulatorID = target.simulatorID!
        let appIDs = target.appIDs!
        let applications = fm.homeDirectoryForCurrentUser.appendingPathComponent("Library/Developer/CoreSimulator/Devices")
            .appendingPathComponent(simulatorID).appendingPathComponent("data/Containers/Bundle/Application")
        let containers = try fm.contentsOfDirectory(at: applications, includingPropertiesForKeys: [.isDirectoryKey])
        var found = Set<String>()
        for container in containers {
            guard try container.resourceValues(forKeys: [.isDirectoryKey]).isDirectory == true else { continue }
            for app in try fm.contentsOfDirectory(at: container, includingPropertiesForKeys: [.isDirectoryKey]) where app.pathExtension == "app" {
                guard let bundle = Bundle(url: app), let appID = bundle.bundleIdentifier, appIDs.contains(appID) else { continue }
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
                    executables.append(CaptureExecutable(kind: "apps", simulatorID: simulatorID, appID: appID,
                        path: path, signingID: identity.identifier, designatedRequirement: identity.requirement, codeHashes: identity.hashes))
                }
            }
        }
        guard found == Set(appIDs) else { throw NSError(domain: "TARGET_APP_INSTALLATION_NOT_FOUND", code: 1) }
    }
    let prepared = configuration.prepared(with: executables)
    try prepared.validatePreparedScope()
    return prepared
}

// A VM capture target names one booted emulator instance. The frozen source is
// that instance's single signed host process, identified by the official
// instance inventory, its exact live command line and its owned HDC listener.
// This deliberately matches the Harmony provider's discovery proof instead of
// inventing a second process identity in the capture layer.
private func prepareVMExecutable(_ target: CaptureTarget) throws -> CaptureExecutable {
    guard let simulatorID = target.simulatorID,
          let uuid = UUID(uuidString: simulatorID)?.uuidString.lowercased() else {
        throw NSError(domain: "VM_TARGET_INSTANCE_IDENTITY_INVALID", code: 1)
    }
    let listURL = URL(fileURLWithPath: "/Applications/DevEco-Studio.app/Contents/tools/emulator/Emulator")
    let listOutput = try captureCommand(listURL.path, ["-list", "-details"])
    guard let instances = try JSONSerialization.jsonObject(with: listOutput) as? [[String: Any]] else {
        throw NSError(domain: "HARMONY_SIMULATOR_INVENTORY_UNCONFIRMED", code: 1)
    }
    let exact = instances.filter {
        ($0["uuid"] as? String)?.lowercased() == uuid && $0["isRunning"] as? String == "true"
    }
    guard exact.count == 1, let instance = exact.first,
          let name = instance["name"] as? String, !name.isEmpty,
          let instancePath = instance["instancePath"] as? String,
          instancePath.hasPrefix("/"), URL(fileURLWithPath: instancePath).lastPathComponent == name else {
        throw NSError(domain: "HARMONY_SIMULATOR_INSTANCE_UNCONFIRMED", code: 1)
    }
    let expectedPrefix = listURL.path + " -start " + name + " "
    let expectedInstanceRoot = instancePath.hasSuffix("/" + name) ? String(instancePath.dropLast(name.count + 1)) : instancePath
    // Match the engine inventory's own fact source: /bin/ps rows for this
    // user, exact startup prefix and the instance root argument. ps args are
    // space-joined, so the instance root is accepted only with a following
    // space or end of line, never as a prefix of another path.
    let psData = try captureCommand("/bin/ps", ["-axww", "-o", "uid=,pid=,args="])
    guard let psText = String(data: psData, encoding: .utf8) else {
        throw NSError(domain: "HARMONY_SIMULATOR_PROCESS_INVENTORY_INVALID", code: 1)
    }
    var matches = 0
    for line in psText.split(separator: "\n") {
        let fields = line.split(separator: " ", maxSplits: 2, omittingEmptySubsequences: true)
        guard fields.count == 3, let uid = Int(fields[0]), uid == Int(getuid()), Int(fields[1]) != nil else { continue }
        let command = String(fields[2])
        guard command.hasPrefix(expectedPrefix) else { continue }
        for root in [instancePath, expectedInstanceRoot] {
            let needle = "-instancePath " + root
            if command.contains(needle + " ") || command.hasSuffix(needle) { matches += 1; break }
        }
    }
    // The exact live process must be unique: two running hosts for one
    // instance would make NAT ownership ambiguous and must fail closed.
    guard matches == 1 else {
        throw NSError(domain: "HARMONY_SIMULATOR_PROCESS_UNCONFIRMED", code: 1)
    }
    let identity = try validatedStaticCode(listURL)
    guard identity.executable.path == listURL.path else {
        throw NSError(domain: "HARMONY_SIMULATOR_EXECUTABLE_PATH_CHANGED", code: 1)
    }
    return CaptureExecutable(kind: "vm", simulatorID: simulatorID, appID: nil,
        path: identity.executable.path, signingID: identity.identifier, designatedRequirement: identity.requirement, codeHashes: identity.hashes)
}

private func captureCommand(_ path: String, _ arguments: [String]) throws -> Data {
    let process = Process()
    let pipe = Pipe()
    process.executableURL = URL(fileURLWithPath: path)
    process.arguments = arguments
    process.standardOutput = pipe
    process.standardError = FileHandle.nullDevice
    try process.run()
    let data = pipe.fileHandleForReading.readDataToEndOfFile()
    process.waitUntilExit()
    guard process.terminationStatus == 0, process.terminationReason == .exit, !data.isEmpty else {
        throw NSError(domain: "HARMONY_SIMULATOR_INVENTORY_UNAVAILABLE", code: Int(process.terminationStatus))
    }
    return data
}

private func validatedStaticCode(_ url: URL) throws -> (identifier: String, executable: URL, hashes: [Data], requirement: String) {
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
    var requirement: SecRequirement?
    let requirementResult = SecCodeCopyDesignatedRequirement(code, [], &requirement)
    guard requirementResult == errSecSuccess, let requirement else { throw NSError(domain: "TARGET_DESIGNATED_REQUIREMENT_UNAVAILABLE", code: Int(requirementResult)) }
    var requirementText: CFString?
    let textResult = SecRequirementCopyString(requirement, [], &requirementText)
    guard textResult == errSecSuccess, let requirementText, !String(requirementText).isEmpty else { throw NSError(domain: "TARGET_DESIGNATED_REQUIREMENT_UNAVAILABLE", code: Int(textResult)) }
    return (identifier, executable.resolvingSymlinksInPath(), Array(Set(hashes + [unique])).sorted { $0.lexicographicallyPrecedes($1) }, requirementText as String)
}

// Called by the containing application's main executable before any UI setup.
// argv is the canonical controller invocation, without the host mode selector.
@_cdecl("vilox_capture_main")
public func viloxCaptureMain(_ argc: Int32, _ argv: UnsafePointer<UnsafePointer<CChar>?>) -> Int32 {
    let arguments = (0..<Int(argc)).map { String(cString: argv[$0]!) }
    let controller = Controller()
    controller.run(arguments: arguments)
    RunLoop.main.run()
    withExtendedLifetime(controller) {}
    return 1
}
