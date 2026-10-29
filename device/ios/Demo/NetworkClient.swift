import Foundation

enum DemoNetworkError: LocalizedError {
    case configuration, authentication, response, http(Int)
    var errorDescription: String? {
        switch self {
        case .configuration: return "Explicit Demo HTTP backend and proxy required"
        case .authentication: return "Proxy authentication is invalid or does not match this route"
        case .response: return "Invalid fixture response"
        case .http(let status): return "HTTP \(status)"
        }
    }
}

private final class DemoRedirectPolicy: NSObject, URLSessionTaskDelegate {
    func urlSession(_ session: URLSession, task: URLSessionTask, willPerformHTTPRedirection response: HTTPURLResponse, newRequest request: URLRequest, completionHandler: @escaping (URLRequest?) -> Void) {
        completionHandler(nil)
    }
}

final class DemoNetworkClient {
    private let origin: URL
    private let proxyAddress: String
    private let session: URLSession

    init() throws {
        let environment = ProcessInfo.processInfo.environment
        guard let api = environment["VILOX_DEMO_API_ORIGIN"], let origin = URL(string: api),
              let apiParts = URLComponents(url: origin, resolvingAgainstBaseURL: false), apiParts.scheme?.lowercased() == "http", apiParts.host != nil, apiParts.user == nil, apiParts.password == nil,
              apiParts.query == nil, apiParts.fragment == nil, apiParts.path.isEmpty || apiParts.path == "/",
              let route = environment["VILOX_DEMO_PROXY_URL"], let parts = URLComponents(string: route), parts.scheme?.lowercased() == "http", let host = parts.url?.host,
              let port = parts.port, port > 0, port < 65536, parts.user == nil, parts.password == nil, parts.query == nil, parts.fragment == nil, parts.path.isEmpty || parts.path == "/" else { throw DemoNetworkError.configuration }
        self.origin = origin
        proxyAddress = String(route.dropFirst("http://".count)).trimmingCharacters(in: CharacterSet(charactersIn: "/"))
        let configuration = URLSessionConfiguration.ephemeral
        // iOS can bypass loopback even with an explicit session proxy. The
        // fixture origin must be reachable through the route (for example the
        // Mac's LAN address); capture assertions verify actual proxy traffic.
        configuration.connectionProxyDictionary = ["HTTPEnable": 1, "HTTPProxy": host, "HTTPPort": port]
        configuration.timeoutIntervalForRequest = 10
        configuration.requestCachePolicy = .reloadIgnoringLocalCacheData
        configuration.urlCache = nil
        session = URLSession(configuration: configuration, delegate: DemoRedirectPolicy(), delegateQueue: nil)
    }

    func request<T: Decodable>(_ method: String, path: String, query: [URLQueryItem] = [], body: [String: String]? = nil, token: String = "") async throws -> T {
        guard path.hasPrefix("/"), !path.hasPrefix("//"), var components = URLComponents(url: origin, resolvingAgainstBaseURL: false) else { throw DemoNetworkError.configuration }
        components.path = path
        components.queryItems = query.isEmpty ? nil : query
        // URLComponents leaves '+' literal, while HTTP query parsers decode it
        // as a space. Preserve a literal plus in fixture input on the wire.
        components.percentEncodedQuery = components.percentEncodedQuery?.replacingOccurrences(of: "+", with: "%2B")
        guard let url = components.url else { throw DemoNetworkError.configuration }
        var request = URLRequest(url: url)
        request.httpMethod = method
        request.setValue("application/json", forHTTPHeaderField: "Accept")
        if !token.isEmpty { request.setValue("Bearer " + token, forHTTPHeaderField: "Authorization") }
        if let body = body {
            request.httpBody = try JSONSerialization.data(withJSONObject: body)
            request.setValue("application/json", forHTTPHeaderField: "Content-Type")
        }
        switch ProxyAuthentication.configuration {
        case .none: break
        case .invalid: throw DemoNetworkError.authentication
        case .credential(let credential):
            guard credential.address == proxyAddress, credential.expiresAt > Date().timeIntervalSince1970 else { throw DemoNetworkError.authentication }
            request.setValue("Basic " + Data(("vilox:" + credential.token).utf8).base64EncodedString(), forHTTPHeaderField: "Proxy-Authorization")
        }
        try Task.checkCancellation()
        let (data, response) = try await session.data(for: request)
        try Task.checkCancellation()
        guard let response = response as? HTTPURLResponse else { throw DemoNetworkError.response }
        guard (200..<300).contains(response.statusCode) else { throw DemoNetworkError.http(response.statusCode) }
        guard data.count <= 65536 else { throw DemoNetworkError.response }
        return try JSONDecoder().decode(T.self, from: data)
    }

    func close() { session.invalidateAndCancel() }
    deinit { session.invalidateAndCancel() }
}
