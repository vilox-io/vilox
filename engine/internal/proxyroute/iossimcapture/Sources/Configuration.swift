import Foundation
import Darwin
import CryptoKit
import Network

struct CaptureTarget: Codable {
    let kind: String
    let simulatorID: String?
    let appIDs: [String]?

    // kind "apps" targets exact signed guest applications inside an iOS
    // simulator; kind "vm" targets the single signed host VM process itself.
    // A VM target carries the guest traffic through the emulator's user-mode
    // NAT, so its only reliable unit of attribution is that frozen host
    // process. simulatorID remains the exact emulator instance identity.
    var valid: Bool {
        simulatorID.flatMap(UUID.init(uuidString:)) == nil ? false :
            kind == "apps" && appIDs.map { !$0.isEmpty && $0.allSatisfy { !$0.isEmpty } } == true ||
            kind == "vm" && appIDs == nil
    }
    var key: String { kind + ":" + (simulatorID ?? "").uppercased() }
}

// Prepared before any NE preferences become effective. VM identity is a single
// frozen process, never the shared executable or an inferred guest App.
struct CaptureExecutable: Codable {
    let kind: String
    let simulatorID: String?
    let appID: String?
    let path: String
    let signingID: String
    let designatedRequirement: String
    let codeHashes: [Data]

    var key: String { kind + ":" + path }
}

struct CaptureConfiguration: Codable {
    let sessionID: String
    let captureID: String
    let generation: String
    let ingressToken: String
    let proxyHost: String
    let proxyPort: UInt16
    let targets: [CaptureTarget]
    let loopbackEndpoints: [String]
    let executableScope: [CaptureExecutable]?

    func prepared(with executables: [CaptureExecutable]) -> CaptureConfiguration {
        CaptureConfiguration(sessionID: sessionID, captureID: captureID, generation: generation,
            ingressToken: ingressToken, proxyHost: proxyHost, proxyPort: proxyPort,
            targets: targets, loopbackEndpoints: loopbackEndpoints, executableScope: executables)
    }

    var identity: String {
        let original = CaptureConfiguration(sessionID: sessionID, captureID: captureID, generation: generation,
            ingressToken: ingressToken, proxyHost: proxyHost, proxyPort: proxyPort, targets: targets,
            loopbackEndpoints: loopbackEndpoints, executableScope: nil)
        return captureDigest(try! captureEncode(original))
    }

    func allowsEndpoint(_ endpoint: String) -> Bool {
        guard let local = captureLoopbackEndpoint(endpoint) else { return true }
        return loopbackEndpoints.contains(local)
    }
    var publicFacts: [String: Any] {
        var value = (try? JSONSerialization.jsonObject(with: captureEncode(self))) as? [String: Any] ?? [:]
        value.removeValue(forKey: "ingressToken")
        value.removeValue(forKey: "executableScope")
        return value
    }

    func validatePreparedScope() throws {
        try validate()
        guard let executableScope, !executableScope.isEmpty,
              Set(executableScope.map { $0.key }).count == executableScope.count,
              executableScope.allSatisfy({ executable in
                  guard !executable.signingID.isEmpty, !executable.designatedRequirement.isEmpty, !executable.codeHashes.isEmpty,
                        executable.codeHashes.allSatisfy({ !$0.isEmpty }),
                        executable.path.hasPrefix("/") else { return false }
                  switch executable.kind {
                  case "apps":
                      guard let simulatorID = executable.simulatorID, let appID = executable.appID,
                            let target = targets.first(where: { $0.kind == "apps" && $0.simulatorID?.caseInsensitiveCompare(simulatorID) == .orderedSame }),
                            target.appIDs?.contains(appID) == true else { return false }
                      let components = URL(fileURLWithPath: executable.path).standardized.pathComponents
                      guard let index = components.firstIndex(of: "Devices"), index > 0,
                            components[index - 1] == "CoreSimulator", components.count > index + 7,
                            components[index + 1].caseInsensitiveCompare(simulatorID) == .orderedSame,
                            Array(components[(index + 2)...(index + 5)]) == ["data", "Containers", "Bundle", "Application"],
                            components[index + 7].hasSuffix(".app") else { return false }
                      return true
                  case "vm":
                      // One target, one frozen signed VM host process. Guest
                      // identity does not exist at this layer; a host path
                      // inside any user data directory is never a VM binary.
                      guard executable.appID == nil, let simulatorID = executable.simulatorID,
                            targets.contains(where: { $0.kind == "vm" && $0.simulatorID?.caseInsensitiveCompare(simulatorID) == .orderedSame }),
                            !executable.path.contains("/CoreSimulator/"), !executable.path.contains("/.Huawei/") else { return false }
                      return true
                  default:
                      return false
                  }
              }), targets.allSatisfy({ target in
                  switch target.kind {
                  case "apps":
                      return target.appIDs!.allSatisfy { appID in executableScope.contains {
                          $0.kind == "apps" && $0.simulatorID?.caseInsensitiveCompare(target.simulatorID!) == .orderedSame && $0.appID == appID
                      } }
                  case "vm":
                      return executableScope.filter {
                          $0.kind == "vm" && $0.simulatorID?.caseInsensitiveCompare(target.simulatorID!) == .orderedSame
                      }.count == 1
                  default:
                      return false
                  }
              }) else { throw NSError(domain: "PREPARED_EXECUTABLE_SCOPE_REQUIRED", code: 1) }
    }

    func validate() throws {
        guard !sessionID.isEmpty, !captureID.isEmpty, !generation.isEmpty, ingressToken.count == 64, proxyHost == "127.0.0.1" || proxyHost == "::1",
              proxyPort > 0, !targets.isEmpty, targets.allSatisfy({ $0.valid }), Set(targets.map { $0.key }).count == targets.count,
              Set(loopbackEndpoints).count == loopbackEndpoints.count, loopbackEndpoints.allSatisfy({ captureLoopbackEndpoint($0) == $0 }) else {
            throw NSError(domain: "ViloxSimulatorCapture", code: 1, userInfo: [NSLocalizedDescriptionKey: "Exact session, loopback ingress and unique simulator/app scopes required"])
        }
    }
}

private func captureLoopbackEndpoint(_ endpoint: String) -> String? {
    guard let split = endpoint.lastIndex(of: ":"), let port = UInt16(endpoint[endpoint.index(after: split)...]),
          port > 0 else { return nil }
    let host = String(endpoint[..<split]).trimmingCharacters(in: CharacterSet(charactersIn: "[]")).lowercased()
    if let ipv4 = IPv4Address(host), ipv4.rawValue.first == 127 {
        return "\(ipv4):\(port)"
    }
    if let ipv6 = IPv6Address(host) {
        let bytes = Array(ipv6.rawValue)
        if bytes.prefix(15).allSatisfy({ $0 == 0 }) && bytes.last == 1 {
            return "[::1]:\(port)"
        }
        if bytes.prefix(10).allSatisfy({ $0 == 0 }) && bytes[10] == 255 && bytes[11] == 255 && bytes[12] == 127 {
            return "\(bytes[12]).\(bytes[13]).\(bytes[14]).\(bytes[15]):\(port)"
        }
    }
    let name = host.hasSuffix(".") ? String(host.dropLast()) : host
    if name == "localhost" || name.hasSuffix(".localhost") {
        return "\(name):\(port)"
    }
    return nil
}

func captureHostBoot() throws -> String {
    var bytes = [CChar](repeating: 0, count: 128)
    var size = bytes.count
    guard sysctlbyname("kern.bootsessionuuid", &bytes, &size, nil, 0) == 0 else { throw NSError(domain: "HOST_BOOT_IDENTITY_UNCONFIRMED", code: 1) }
    return String(cString: bytes)
}

func output(_ value: Any) {
    if let data = try? JSONSerialization.data(withJSONObject: value, options: [.sortedKeys]),
       let text = String(data: data, encoding: .utf8) { print(text) }
}

// Private host/provider protocol. Registry identity is independent of any entry.
let captureCheckpointContract = "mac_app_proxy_source_prefix_v2"

struct CaptureCheckpointBudgets: Codable {
    let heldBytes: UInt64
    let sources: UInt64
    let durationNanos: UInt64
}
struct CaptureCheckpointExpected: Codable {
    let cutEpoch: UInt64
    let rosterSha256: String
    let producerReceiptSha256: String
}
struct CaptureCheckpointRequest: Codable {
    let contract: String
    let checkpointID: String
    let budgets: CaptureCheckpointBudgets?
    let expected: CaptureCheckpointExpected?
    let hostCommitReceiptSha256: String?
    let reason: String?

    func validate(_ action: String) throws {
        guard contract == captureCheckpointContract, captureCheckpointIDValid(checkpointID) else {
            throw NSError(domain: "CHECKPOINT_IDENTITY_REQUIRED", code: 1)
        }
        let valid: Bool
        switch action {
        case "checkpoint-begin":
            valid = budgets.map { $0.heldBytes > 0 && $0.sources > 0 && $0.durationNanos > 0 && $0.durationNanos <= UInt64(Int64.max) } == true &&
                expected == nil && hostCommitReceiptSha256 == nil && reason == nil
        case "checkpoint-status": valid = budgets == nil && expected == nil && hostCommitReceiptSha256 == nil && reason == nil
        case "checkpoint-release":
            valid = budgets == nil && expected.map { $0.cutEpoch > 0 && captureCheckpointDigestValid($0.rosterSha256) && captureCheckpointDigestValid($0.producerReceiptSha256) } == true &&
                hostCommitReceiptSha256.map(captureCheckpointDigestValid) == true && reason == nil
        case "checkpoint-cancel": valid = budgets == nil && expected == nil && hostCommitReceiptSha256 == nil && reason.map { !$0.isEmpty && $0.utf8.count <= 512 } == true
        default: valid = false
        }
        guard valid else { throw NSError(domain: "CHECKPOINT_REQUEST_INVALID", code: 1) }
    }
}
func captureCheckpointDigestValid(_ value: String) -> Bool {
    value.range(of: "^[0-9a-f]{64}$", options: .regularExpression) != nil
}
func captureCheckpointIDValid(_ value: String) -> Bool {
    !value.isEmpty && value.utf8.count <= 128 && value.range(of: "^[a-zA-Z0-9_-]+$", options: .regularExpression) != nil
}

struct CaptureRegistryIdentity: Codable, Equatable {
    let registryID: String
    let registryEpoch: String
    let providerEpoch: String
    let registryRevision: UInt64
    var valid: Bool { captureSafeID(registryID) && captureSafeID(registryEpoch) }
    func sameRegistry(_ other: CaptureRegistryIdentity) -> Bool {
        registryID == other.registryID && registryEpoch == other.registryEpoch
    }
}
struct CaptureRegistryConfiguration: Codable {
    let registryID: String
    let registryEpoch: String
    let hostBoot: String
    let componentIdentity: String
    var wellFormed: Bool {
        captureSafeID(registryID) && captureSafeID(registryEpoch) && !hostBoot.isEmpty &&
        componentIdentity.range(of: "^[0-9a-f]{64}$", options: .regularExpression) != nil
    }
    var valid: Bool { wellFormed && componentIdentity == buildIdentity }
}
// Installation ownership survives a registry lifetime and component update.
struct CaptureManagementConfiguration: Codable {
    let ownerBundleID: String
    let providerBundleID: String
    var valid: Bool { ownerBundleID == "dev.vilox.studio" && providerBundleID == "dev.vilox.simulatorcapture.provider" }
}
// Written only after the original zero-entry shutdown and actual disconnection.
// This is not an active provider configuration and contains no entry targets.
struct CaptureRetiredRegistry: Codable {
    let configuration: CaptureRegistryConfiguration
    let registry: CaptureRegistryIdentity
    let operationID: String
    var valid: Bool {
        configuration.wellFormed && registry.valid && captureSafeID(registry.providerEpoch) && captureSafeID(operationID) &&
        registry.registryID == configuration.registryID && registry.registryEpoch == configuration.registryEpoch
    }
}
// Resource lifecycle is independent from the incomplete source journal. This
// current contract never acknowledges missing events or supplies an input EOF.
struct CaptureJournalFailure: Codable, Equatable {
    let contract: String
    let operation: String
    let errorDomain: String
    let errorCode: Int
    let observedSequence: UInt64
    let appendedThrough: UInt64
    let committedAfter: UInt64
    let deliveredThrough: UInt64
}
struct CaptureStoppedLossTerminal: Codable, Equatable {
    let contract: String
    let stopOperationID: String
    let registry: CaptureRegistryIdentity
    let sessionID: String
    let captureID: String
    let generation: String
    let configurationHash: String
    let buildIdentity: String
    let journalID: String
    let failure: CaptureJournalFailure
    let sequence: UInt64
    let appendedThrough: UInt64
    let committedAfter: UInt64
    let deliveredThrough: UInt64
    let drained: Bool
    let callbacksJoined: Bool
    let activeFlows: Int
    let admissionFenced: Bool
    let journalWriterClosed: Bool
    let journalRetained: Bool
}
struct CaptureRegistryRequest: Codable {
    let action: String
    let operationID: String
    let registry: CaptureRegistryIdentity
    let configuration: CaptureConfiguration?
    let sessionID: String
    let captureID: String
    let generation: String
    let configurationHash: String
    let after: UInt64
    let highWatermark: UInt64
    let journalID: String
    let bootstrap: Bool
    let checkpoint: CaptureCheckpointRequest?
    var lossRetirement: CaptureStoppedLossTerminal? = nil

    var readOnly: Bool { action == "status" || action == "operation-status" || action == "checkpoint-status" }
    func prepared(_ configuration: CaptureConfiguration) -> CaptureRegistryRequest {
        CaptureRegistryRequest(action: action, operationID: operationID, registry: registry, configuration: configuration,
            sessionID: sessionID, captureID: captureID, generation: generation, configurationHash: configurationHash,
            after: after, highWatermark: highWatermark, journalID: journalID, bootstrap: bootstrap, checkpoint: checkpoint, lossRetirement: lossRetirement)
    }
    func validate() throws {
        guard registry.valid, ["add", "drain", "stop", "remove", "shutdown", "status", "operation-status", "checkpoint-begin", "checkpoint-status", "checkpoint-release", "checkpoint-cancel"].contains(action),
              readOnly || captureSafeID(operationID),
              !bootstrap || (action == "add" && registry.providerEpoch.isEmpty && registry.registryRevision == 0) else {
            throw NSError(domain: "REGISTRY_REQUEST_INVALID", code: 1)
        }
        if action == "add" {
            guard let configuration, configuration.sessionID == sessionID, configuration.captureID == captureID,
                  configuration.generation == generation, configuration.identity == configurationHash else {
                throw NSError(domain: "REGISTRY_ENTRY_CONFIGURATION_CHANGED", code: 1)
            }
            try configuration.validate()
        } else if configuration != nil { throw NSError(domain: "REGISTRY_CONFIGURATION_NOT_ALLOWED", code: 1) }
        if lossRetirement != nil && action != "remove" { throw NSError(domain: "LOSS_RETIREMENT_NOT_ALLOWED", code: 1) }
        if action.hasPrefix("checkpoint-") {
            guard let checkpoint, captureSafeID(registry.providerEpoch), captureCheckpointIDValid(journalID), captureCheckpointDigestValid(configurationHash) else {
                throw NSError(domain: "CHECKPOINT_IDENTITY_REQUIRED", code: 1)
            }
            try checkpoint.validate(action)
        } else if checkpoint != nil { throw NSError(domain: "CHECKPOINT_NOT_ALLOWED", code: 1) }
        if action != "shutdown" && !(action == "status" && captureID.isEmpty) {
            guard !sessionID.isEmpty, !captureID.isEmpty, !generation.isEmpty, configurationHash.count == 64 else {
                throw NSError(domain: "REGISTRY_ENTRY_IDENTITY_REQUIRED", code: 1)
            }
        }
    }
}
func captureEncode<T: Encodable>(_ value: T) throws -> Data {
    let encoder = JSONEncoder()
    encoder.outputFormatting = [.sortedKeys, .withoutEscapingSlashes]
    return try encoder.encode(value)
}
func captureDigest(_ data: Data) -> String { SHA256.hash(data: data).map { String(format: "%02x", $0) }.joined() }
private func captureSafeID(_ value: String) -> Bool {
    !value.isEmpty && value.count <= 128 && value.unicodeScalars.allSatisfy { CharacterSet.alphanumerics.contains($0) || $0 == "_" || $0 == "-" }
}

// Provider-owned ledger serves only exact original-operation IPC queries.
// The user-owned child receipt retains final results after manager retirement.
final class CaptureRegistryJournal {
    private let directory: URL
    init(_ identity: CaptureRegistryIdentity, create: Bool = false) throws {
        guard identity.valid else { throw NSError(domain: "REGISTRY_IDENTITY_REQUIRED", code: 1) }
        directory = FileManager.default.temporaryDirectory.appendingPathComponent("vilox-capture-registries", isDirectory: true)
            .appendingPathComponent(identity.registryEpoch, isDirectory: true)
        if create { try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true, attributes: [.posixPermissions: 0o700]) }
        let attrs = try FileManager.default.attributesOfItem(atPath: directory.path)
        guard attrs[.type] as? FileAttributeType == .typeDirectory, (attrs[.ownerAccountID] as? NSNumber)?.uint32Value == getuid(),
              ((attrs[.posixPermissions] as? NSNumber)?.intValue ?? 0) & 0o077 == 0 else { throw NSError(domain: "REGISTRY_JOURNAL_OWNER_CHANGED", code: 1) }
    }
    func start(_ identity: CaptureRegistryIdentity) throws {
        try write(["registryID": identity.registryID, "registryEpoch": identity.registryEpoch, "providerEpoch": identity.providerEpoch, "buildIdentity": buildIdentity], name: "provider", createOnly: true)
    }
    func read(_ operationID: String) throws -> [String: Any] {
        guard captureSafeID(operationID) else { throw NSError(domain: "REGISTRY_OPERATION_REQUIRED", code: 1) }
        let url = directory.appendingPathComponent(operationID + ".json")
        guard let value = try JSONSerialization.jsonObject(with: Data(contentsOf: url)) as? [String: Any] else { throw NSError(domain: "REGISTRY_RECEIPT_INVALID", code: 1) }
        return value
    }
    func admit(_ request: CaptureRegistryRequest) throws {
        let owner: [String: Any] = ["registryID": request.registry.registryID, "registryEpoch": request.registry.registryEpoch,
            "captureID": request.captureID, "sessionID": request.sessionID, "generation": request.generation,
            "configurationHash": request.configurationHash, "action": request.action]
        try write(["requestHash": captureDigest(try captureEncode(request)), "owner": owner, "operationState": "running"], name: request.operationID, createOnly: true)
    }
    func finish(_ request: CaptureRegistryRequest, _ result: [String: Any]) throws {
        let original = try read(request.operationID)
        guard original["requestHash"] as? String == captureDigest(try captureEncode(request)) else { throw NSError(domain: "REGISTRY_OPERATION_OWNER_CHANGED", code: 1) }
        try write(["requestHash": original["requestHash"]!, "owner": original["owner"]!, "operationState": result["operationState"] ?? "completed", "result": result], name: request.operationID, createOnly: false)
    }
    private func write(_ value: [String: Any], name: String, createOnly: Bool) throws {
        guard captureSafeID(name) else { throw NSError(domain: "REGISTRY_OPERATION_REQUIRED", code: 1) }
        let destination = directory.appendingPathComponent(name + ".json").path
        let temporary = directory.appendingPathComponent(".receipt-" + UUID().uuidString).path
        let fd = open(temporary, O_CREAT | O_EXCL | O_WRONLY, 0o600)
        guard fd >= 0 else { throw NSError(domain: "REGISTRY_JOURNAL_OPEN", code: Int(errno)) }
        defer { close(fd); unlink(temporary) }
        let data = try JSONSerialization.data(withJSONObject: value, options: [.sortedKeys, .withoutEscapingSlashes])
        try data.withUnsafeBytes { bytes in
            var offset = 0
            while offset < bytes.count {
                let count = Darwin.write(fd, bytes.baseAddress!.advanced(by: offset), bytes.count - offset)
                guard count > 0 else { throw NSError(domain: "REGISTRY_JOURNAL_WRITE", code: Int(errno)) }
                offset += count
            }
        }
        guard fsync(fd) == 0 else { throw NSError(domain: "REGISTRY_JOURNAL_SYNC", code: Int(errno)) }
        if createOnly {
            guard link(temporary, destination) == 0 else { throw NSError(domain: "REGISTRY_OPERATION_ALREADY_EXISTS", code: Int(errno)) }
        } else { guard rename(temporary, destination) == 0 else { throw NSError(domain: "REGISTRY_JOURNAL_SYNC", code: Int(errno)) } }
        let dir = open(directory.path, O_RDONLY)
        guard dir >= 0 else { throw NSError(domain: "REGISTRY_JOURNAL_SYNC", code: Int(errno)) }
        defer { close(dir) }
        guard fsync(dir) == 0 else { throw NSError(domain: "REGISTRY_JOURNAL_SYNC", code: Int(errno)) }
    }
}

func captureProcessPath(_ pid: pid_t) throws -> String {
    var path = [CChar](repeating: 0, count: 4 * Int(MAXPATHLEN))
    guard pid > 1, proc_pidpath(pid, &path, UInt32(path.count)) > 0 else { throw NSError(domain: "REGISTRY_ENGINE_PROCESS_UNCONFIRMED", code: 1) }
    return String(cString: path)
}
