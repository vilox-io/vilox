import Foundation

struct CaptureTarget: Codable {
    let simulatorID: String
    let appIDs: [String]
}

// Prepared by the controller before any NE preferences become effective. The
// signing identifier is the executable identity, not its outer App identifier.
struct CaptureExecutable: Codable {
    let simulatorID: String
    let appID: String
    let path: String
    let signingID: String
    let codeHashes: [Data]
}

struct CaptureConfiguration: Codable {
    let sessionID: String
    let captureID: String
    let generation: String
    let ingressToken: String
    let proxyHost: String
    let proxyPort: UInt16
    let targets: [CaptureTarget]
    let executableScope: [CaptureExecutable]?

    func prepared(with executables: [CaptureExecutable]) -> CaptureConfiguration {
        CaptureConfiguration(sessionID: sessionID, captureID: captureID, generation: generation,
            ingressToken: ingressToken, proxyHost: proxyHost, proxyPort: proxyPort,
            targets: targets, executableScope: executables)
    }

    func validatePreparedScope() throws {
        try validate()
        guard let executableScope, !executableScope.isEmpty,
              Set(executableScope.map { $0.path }).count == executableScope.count,
              executableScope.allSatisfy({ executable in
                  guard !executable.signingID.isEmpty, !executable.codeHashes.isEmpty,
                        executable.codeHashes.allSatisfy({ !$0.isEmpty }),
                        let target = targets.first(where: { $0.simulatorID.caseInsensitiveCompare(executable.simulatorID) == .orderedSame }),
                        target.appIDs.contains(executable.appID) else { return false }
                  let components = URL(fileURLWithPath: executable.path).standardized.pathComponents
                  guard let index = components.firstIndex(of: "Devices"), index > 0,
                        components[index - 1] == "CoreSimulator", components.count > index + 7,
                        components[index + 1].caseInsensitiveCompare(target.simulatorID) == .orderedSame,
                        Array(components[(index + 2)...(index + 5)]) == ["data", "Containers", "Bundle", "Application"],
                        components[index + 7].hasSuffix(".app") else { return false }
                  return executable.path.hasPrefix("/")
              }),
              targets.allSatisfy({ target in target.appIDs.allSatisfy({ appID in executableScope.contains(where: {
                  $0.simulatorID.caseInsensitiveCompare(target.simulatorID) == .orderedSame && $0.appID == appID
              }) }) }) else { throw NSError(domain: "PREPARED_EXECUTABLE_SCOPE_REQUIRED", code: 1) }
    }

    func validate() throws {
        guard !sessionID.isEmpty, !captureID.isEmpty, !generation.isEmpty, ingressToken.count == 64, proxyHost == "127.0.0.1" || proxyHost == "::1",
              proxyPort > 0, !targets.isEmpty,
              targets.allSatisfy({ UUID(uuidString: $0.simulatorID) != nil && !$0.appIDs.isEmpty && $0.appIDs.allSatisfy({ !$0.isEmpty }) }),
              Set(targets.map { $0.simulatorID.uppercased() }).count == targets.count else {
            throw NSError(domain: "ViloxSimulatorCapture", code: 1, userInfo: [NSLocalizedDescriptionKey: "Exact session, loopback ingress and unique simulator/app scopes required"])
        }
    }
}

func output(_ value: Any) {
    if let data = try? JSONSerialization.data(withJSONObject: value, options: [.sortedKeys]),
       let text = String(data: data, encoding: .utf8) { print(text) }
}
