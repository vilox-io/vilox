import Foundation

// Development Demo only. CoreDevice stages this one-shot configuration in the
// App's private cache, keeping the random proxy credential out of UI evidence.
enum ProxyAuthentication {
    struct Credential: Decodable {
        let address: String
        let token: String
        let expiresAt: TimeInterval
    }

    enum Configuration {
        case none
        case credential(Credential)
        case invalid
    }

    static let configuration: Configuration = consume()

    private static func consume() -> Configuration {
        guard let cache = FileManager.default.urls(for: .cachesDirectory, in: .userDomainMask).first else { return .invalid }
        let file = cache.appendingPathComponent("vilox-proxy-auth.json", isDirectory: false)
        guard FileManager.default.fileExists(atPath: file.path) else { return .none }
        do {
            let data = try Data(contentsOf: file)
            try FileManager.default.removeItem(at: file)
            let credential = try JSONDecoder().decode(Credential.self, from: data)
            guard credential.token.count >= 24,
                  credential.expiresAt > Date().timeIntervalSince1970 else { return .invalid }
            return .credential(credential)
        } catch { return .invalid }
    }
}
