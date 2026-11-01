import Foundation
import LabNetworking

/// Lab network client. Every request carries X-Lab-Client and X-Lab-Run.
///
/// gRPC uses NIO HTTP/2 because URLSession does not expose trailing HEADERS.
/// TLS keeps the system certificate and hostname checks for every transport.
enum Net {
    static let session: URLSession = {
        let c = URLSessionConfiguration.ephemeral
        c.httpAdditionalHeaders = ["X-Lab-Client": "ios", "X-Lab-Run": LabConfig.run,
                                  "X-Lab-Server-Instance": LabConfig.serverInstance]
        c.requestCachePolicy = .reloadIgnoringLocalCacheData
        return URLSession(configuration: c)
    }()

    static func url(_ path: String) -> URL {
        precondition(!LabConfig.server.isEmpty, "LAB_PREPARATION_REQUIRED: labServer")
        return URL(string: LabConfig.server + path)!
    }

    static func get(_ path: String) async throws -> (Int, Data) {
        let (data, res) = try await session.data(from: url(path))
        return ((res as? HTTPURLResponse)?.statusCode ?? 0, data)
    }

    static func post(_ path: String, json: [String: Any]) async throws -> (Int, Data) {
        var req = URLRequest(url: url(path))
        req.httpMethod = "POST"
        req.setValue("application/json", forHTTPHeaderField: "Content-Type")
        req.httpBody = try JSONSerialization.data(withJSONObject: json)
        let (data, res) = try await session.data(for: req)
        return ((res as? HTTPURLResponse)?.statusCode ?? 0, data)
    }

    static func object(_ data: Data) -> [String: Any] {
        (try? JSONSerialization.jsonObject(with: data)) as? [String: Any] ?? [:]
    }

    static func grpcEcho(_ message: String) async throws -> String {
        let response = try await LabGRPC.echo(url: url("/vilox.lab.v1.Lab/Echo"), message: message,
            headers: ["X-Lab-Client": "ios", "X-Lab-Run": LabConfig.run,
                      "X-Lab-Server-Instance": LabConfig.serverInstance])
        return try response.echoMessage()
    }

    static func wsEcho(_ text: String) async throws -> String {
        var comps = URLComponents(url: url("/api/ws"), resolvingAgainstBaseURL: false)!
        comps.scheme = comps.scheme == "https" ? "wss" : "ws"
        let task = session.webSocketTask(with: comps.url!)
        task.resume()
        defer { task.cancel(with: .normalClosure, reason: nil) }
        try await task.send(.string(text))
        switch try await task.receive() {
        case .string(let s): return s
        case .data(let d): return String(decoding: d, as: UTF8.self)
        @unknown default: return ""
        }
    }

    /// Streams /api/sse; onTick runs on the main actor for every `event: tick`.
    static func sse(_ path: String, onTick: @MainActor @escaping (String) -> Void) async throws {
        let (bytes, res) = try await session.bytes(from: url(path))
        guard (res as? HTTPURLResponse)?.statusCode == 200 else { throw URLError(.badServerResponse) }
        var event = "message"
        for try await line in bytes.lines {
            if line.hasPrefix("event: ") { event = String(line.dropFirst(7)) }
            else if line.hasPrefix("data: "), event == "tick" { let d = String(line.dropFirst(6)); await onTick(d) }
            // AsyncLineSequence skips blank lines, so reset after each data line.
            if line.hasPrefix("data: ") { event = "message" }
        }
    }
}
