import Foundation

struct CaptureTarget: Codable {
    let simulatorID: String
    let appIDs: [String]
}

struct CaptureConfiguration: Codable {
    let sessionID: String
    let captureID: String
    let generation: String
    let ingressToken: String
    let proxyHost: String
    let proxyPort: UInt16
    let targets: [CaptureTarget]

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
