import Foundation
import Network
import Security
import CryptoKit

public enum LabFixtureTLSError: Error, LocalizedError {
    case invalidMaterial
    case originMismatch
    case instanceMismatch
    public var errorDescription: String? {
        switch self {
        case .invalidMaterial: return "LAB_FIXTURE_TLS_MATERIAL_INVALID"
        case .originMismatch: return "LAB_FIXTURE_TLS_ORIGIN_MISMATCH"
        case .instanceMismatch: return "LAB_FIXTURE_TLS_INSTANCE_MISMATCH"
        }
    }
}

/// An explicitly prepared Lab fixture anchor, scoped to one HTTPS origin.
/// For that origin only, the fixture CA is trusted in addition to the system
/// store, matching the Android Lab (system + user CAs), so a capture CA the
/// tester installed in the simulator keychain is accepted. It never changes a
/// keychain, system trust setting or another origin's trust.
public final class LabFixtureTLS: @unchecked Sendable {
    public let origin: URL
    private let certificate: SecCertificate
    private static let verificationQueue = DispatchQueue(label: "dev.vilox.lab.fixture-tls")

    public static func launchArgument(_ raw: String?, instance: String) throws -> LabFixtureTLS? {
        guard let raw else { return nil }
        struct Prepared: Decodable {
            let origin: URL
            let instance: String
            let caDerBase64: String
            let caSha256: String
        }
        guard let data = raw.data(using: .utf8), let prepared = try? JSONDecoder().decode(Prepared.self, from: data),
              let certificate = Data(base64Encoded: prepared.caDerBase64) else { throw LabFixtureTLSError.invalidMaterial }
        guard !instance.isEmpty, prepared.instance == instance else { throw LabFixtureTLSError.instanceMismatch }
        return try LabFixtureTLS(origin: prepared.origin, caDER: certificate, caSHA256: prepared.caSha256)
    }

    public init(origin: URL, caDER: Data, caSHA256: String) throws {
        guard let parts = URLComponents(url: origin, resolvingAgainstBaseURL: false),
              parts.scheme == "https", parts.host?.isEmpty == false, parts.user == nil, parts.password == nil,
              parts.path.isEmpty, parts.query == nil, parts.fragment == nil,
              caSHA256 == SHA256.hash(data: caDER).map({ String(format: "%02x", $0) }).joined(),
              let certificate = SecCertificateCreateWithData(nil, caDER as CFData) else {
            throw LabFixtureTLSError.invalidMaterial
        }
        self.origin = origin
        self.certificate = certificate
    }

    public func acceptsOrigin(_ url: URL) -> Bool {
        url.scheme == "https" && url.host?.lowercased() == origin.host?.lowercased() &&
            (url.port ?? 443) == (origin.port ?? 443) && url.user == nil && url.password == nil
    }

    private func evaluate(_ trust: SecTrust, hostname: String) -> Bool {
        // SSL policy still verifies the actual requested hostname, server EKU,
        // validity and chain signatures. Anchors are this fixture CA plus the
        // device's installed roots; nothing is trust-all.
        guard SecTrustSetPolicies(trust, SecPolicyCreateSSL(true, hostname as CFString)) == errSecSuccess,
              SecTrustSetAnchorCertificates(trust, [certificate] as CFArray) == errSecSuccess,
              SecTrustSetAnchorCertificatesOnly(trust, false) == errSecSuccess else { return false }
        return SecTrustEvaluateWithError(trust, nil)
    }

    func configure(_ options: NWProtocolTLS.Options, url: URL) throws {
        guard acceptsOrigin(url), let hostname = url.host else { throw LabFixtureTLSError.originMismatch }
        sec_protocol_options_set_verify_block(options.securityProtocolOptions, { _, trust, complete in
            let reference = sec_trust_copy_ref(trust).takeRetainedValue()
            complete(self.evaluate(reference, hostname: hostname))
        }, Self.verificationQueue)
    }

    public func session(configuration: URLSessionConfiguration) -> URLSession {
        URLSession(configuration: configuration, delegate: SessionDelegate(self), delegateQueue: nil)
    }

    private final class SessionDelegate: NSObject, URLSessionDelegate, @unchecked Sendable {
        let fixture: LabFixtureTLS
        init(_ fixture: LabFixtureTLS) { self.fixture = fixture }
        func urlSession(_ session: URLSession, didReceive challenge: URLAuthenticationChallenge,
                        completionHandler: @escaping (URLSession.AuthChallengeDisposition, URLCredential?) -> Void) {
            let space = challenge.protectionSpace
            guard space.authenticationMethod == NSURLAuthenticationMethodServerTrust,
                  space.protocol == "https", space.host.lowercased() == fixture.origin.host?.lowercased(),
                  space.port == (fixture.origin.port ?? 443) else {
                completionHandler(.performDefaultHandling, nil)
                return
            }
            guard let trust = space.serverTrust, fixture.evaluate(trust, hostname: space.host) else {
                completionHandler(.cancelAuthenticationChallenge, nil)
                return
            }
            completionHandler(.useCredential, URLCredential(trust: trust))
        }
    }
}
