import Foundation
import CryptoKit
import LabNetworking
import OSLog

/// Lab network client. Every request carries X-Lab-Client and X-Lab-Run.
///
/// gRPC uses NIO HTTP/2 because URLSession does not expose trailing HEADERS.
/// Prepared fixture TLS changes only this App's anchor for its exact HTTPS
/// origin. Certificate chain, validity and hostname checks remain mandatory.
enum Net {
    private static let logger = Logger(subsystem: "dev.vilox.lab", category: "network")
    private static let fixtureTLS = Result { try LabFixtureTLS.launchArgument(
        LabConfig.value("labFixtureTLS"), instance: LabConfig.serverInstance) }
    static let session: Result<URLSession, Error> = Result {
        let fixture = try fixtureTLS.get()
        let c = URLSessionConfiguration.ephemeral
        c.httpAdditionalHeaders = ["X-Lab-Client": "ios", "X-Lab-Run": LabConfig.run,
                                  "X-Lab-Server-Instance": LabConfig.serverInstance]
        c.requestCachePolicy = .reloadIgnoringLocalCacheData
        if !LabConfig.proxy.isEmpty {
            let parts = LabConfig.proxy.split(separator: ":", maxSplits: 1, omittingEmptySubsequences: false)
            guard parts.count == 2, !parts[0].isEmpty, let port = Int(parts[1]), (1...65535).contains(port) else {
                preconditionFailure("LAB_PROXY_INVALID")
            }
            // kCFNetworkProxiesHTTPS* are unavailable on iOS; dictionary keys are strings.
            c.connectionProxyDictionary = ["HTTPEnable": 1, "HTTPProxy": String(parts[0]), "HTTPPort": port,
                                           "HTTPSEnable": 1, "HTTPSProxy": String(parts[0]), "HTTPSPort": port]
        }
        return fixture?.session(configuration: c) ?? URLSession(configuration: c)
    }
    static var serverDescription: String {
        switch fixtureTLS {
        case .success(let fixture): return fixture?.origin.absoluteString ?? LabConfig.server
        case .failure(let error): return error.localizedDescription
        }
    }

    static func url(_ path: String) throws -> URL {
        precondition(!LabConfig.server.isEmpty, "LAB_PREPARATION_REQUIRED: labServer")
        let server = try fixtureTLS.get()?.origin.absoluteString ?? LabConfig.server
        guard let url = URL(string: server + path) else { throw URLError(.badURL) }
        return url
    }

    static func get(_ path: String, token: String = "") async throws -> (Int, Data) {
        var req = URLRequest(url: try url(path))
        if !token.isEmpty { req.setValue("Bearer " + token, forHTTPHeaderField: "Authorization") }
        return try await execute(req)
    }

    static func post(_ path: String, json: [String: Any], token: String = "") async throws -> (Int, Data) {
        var req = URLRequest(url: try url(path))
        req.httpMethod = "POST"
        req.setValue("application/json", forHTTPHeaderField: "Content-Type")
        if !token.isEmpty { req.setValue("Bearer " + token, forHTTPHeaderField: "Authorization") }
        req.httpBody = try JSONSerialization.data(withJSONObject: json)
        return try await execute(req)
    }

    private static func execute(_ request: URLRequest) async throws -> (Int, Data) {
        let id = UUID().uuidString
        var endpoint = URLComponents(url: request.url!, resolvingAgainstBaseURL: false)!
        endpoint.user = nil; endpoint.password = nil; endpoint.query = nil; endpoint.fragment = nil
        let context = "run=\(LabConfig.run) instance=\(LabConfig.serverInstance) request=\(id) method=\(request.httpMethod ?? "GET") url=\(endpoint.string!)"
        logger.notice("start \(context, privacy: .public)")
        do {
            let (data, response) = try await session.get().data(for: request)
            let status = (response as? HTTPURLResponse)?.statusCode ?? 0
            logger.notice("response \(context, privacy: .public) status=\(status)")
            return (status, data)
        } catch {
            logger.error("failure \(context, privacy: .public) \(failureDescription(error), privacy: .public)")
            throw error
        }
    }

    /// Keep the original error chain visible without logging requests or the
    /// unrestricted userInfo dictionary, which may contain sensitive values.
    static func failureDescription(_ error: Error) -> String {
        describe(error as NSError, visited: [])
    }

    private static func describe(_ error: NSError, visited: Set<ObjectIdentifier>) -> String {
        let identity = ObjectIdentifier(error)
        guard !visited.contains(identity) else { return "\(error.domain)(\(error.code)) [already recorded]" }
        let visited = visited.union([identity])
        var fields = ["\(error.domain)(\(error.code)): \(diagnosticText(error.localizedDescription))"]
        // CFNetwork supplies path/stream facts in these opaque diagnostic
        // fields. Preserve them as text; never infer permission from a code.
        for key in [NSDebugDescriptionErrorKey, "_NSURLErrorNWPathKey", "_kCFStreamErrorDomainKey", "_kCFStreamErrorCodeKey"] {
            if let value = error.userInfo[key] {
                fields.append("\(key)=\(diagnosticText(String(describing: value)))")
            }
        }
        if let underlying = error.userInfo[NSUnderlyingErrorKey] as? NSError {
            fields.append("underlying={\(describe(underlying, visited: visited))}")
        }
        if let underlying = error.userInfo[NSMultipleUnderlyingErrorsKey] as? [NSError] {
            fields.append("underlying=[\(underlying.map { describe($0, visited: visited) }.joined(separator: "; "))]")
        }
        return fields.joined(separator: "; ")
    }

    private static let diagnosticURLs = try! NSRegularExpression(pattern: "https?://[^\\s<>\\\"']+", options: .caseInsensitive)

    private static func diagnosticText(_ text: String) -> String {
        var result = text
        for match in diagnosticURLs.matches(in: text, range: NSRange(text.startIndex..., in: text)).reversed() {
            let range = Range(match.range, in: result)!
            guard var url = URLComponents(string: String(result[range])) else {
                result.replaceSubrange(range, with: "[URL]")
                continue
            }
            url.user = nil; url.password = nil; url.query = nil; url.fragment = nil
            result.replaceSubrange(range, with: url.string ?? "[URL]")
        }
        return result
    }

    static func object(_ data: Data) -> [String: Any] {
        (try? JSONSerialization.jsonObject(with: data)) as? [String: Any] ?? [:]
    }

    static func grpcEcho(_ message: String) async throws -> LabEchoReply {
        let response = try await LabGRPC.echo(url: url("/vilox.lab.v1.Lab/Echo"), message: message,
            headers: ["X-Lab-Client": "ios", "X-Lab-Run": LabConfig.run,
                      "X-Lab-Server-Instance": LabConfig.serverInstance], fixtureTLS: fixtureTLS.get(),
            proxy: LabConfig.proxy.isEmpty ? nil : LabConfig.proxy)
        return try response.echoReply()
    }

    static let grpcBurstRequests = 700
    static let grpcBurstConcurrency = 8

    struct GRPCBurstFailure: Sendable {
        let request: Int
        let detail: String
    }

    struct GRPCBurstProgress: Sendable {
        let planned = Net.grpcBurstRequests
        let concurrency = Net.grpcBurstConcurrency
        var scheduled = 0
        var completed = 0
        var succeeded = 0
        var failed = 0
        var running = true
        var cancelled = false
        var firstServerCount: Int64?
        var lastServerCount: Int64?
        var failures: [GRPCBurstFailure] = []

        var outcome: String {
            if running { return "running" }
            if cancelled { return "cancelled" }
            return completed == planned && succeeded == planned && failed == 0 ? "passed" : "failed"
        }
        var summary: String {
            "gRPC burst: planned=\(planned), scheduled=\(scheduled), completed=\(completed), succeeded=\(succeeded), failed=\(failed), unscheduled=\(planned - scheduled), concurrency=\(concurrency), running=\(running), outcome=\(outcome)"
        }
    }

    private enum GRPCBurstReply: Sendable {
        case succeeded(request: Int, serverCount: Int64)
        case failed(request: Int, error: String)
    }

    private static func grpcBurstRequest(_ ordinal: Int) async -> GRPCBurstReply {
        do {
            try Task.checkCancellation()
            // Reuse the real unary call: its bootstrap creates one connection
            // and closes it when that invocation ends. No retries or pooling.
            let reply = try await grpcEcho("hello")
            guard reply.message == "hello", reply.count > 0 else {
                return .failed(request: ordinal, error: "Echo response mismatch: message=\(String(reflecting: reply.message)), count=\(reply.count)")
            }
            return .succeeded(request: ordinal, serverCount: reply.count)
        } catch {
            let native = error as NSError
            return .failed(request: ordinal, error: "\(native.domain)(\(native.code)): \(native.localizedDescription)")
        }
    }

    /// Explicit fixture pressure: 700 real calls, at most eight in flight.
    /// Cancellation stops scheduling and propagates through the existing gRPC
    /// cancellation handler to close active connections; every error is kept.
    @MainActor
    static func grpcBurst(onProgress: (GRPCBurstProgress) -> Void) async {
        var progress = GRPCBurstProgress()
        await withTaskGroup(of: GRPCBurstReply.self) { group in
            while progress.scheduled < min(progress.planned, progress.concurrency), !Task.isCancelled {
                progress.scheduled += 1
                let ordinal = progress.scheduled
                group.addTask { await grpcBurstRequest(ordinal) }
            }
            onProgress(progress)
            while let reply = await group.next() {
                progress.completed += 1
                switch reply {
                case .failed(let request, let error):
                    progress.failed += 1
                    progress.failures.append(GRPCBurstFailure(request: request, detail: error))
                case .succeeded(_, let count):
                    progress.succeeded += 1
                    progress.firstServerCount = min(progress.firstServerCount ?? count, count)
                    progress.lastServerCount = max(progress.lastServerCount ?? count, count)
                }
                if Task.isCancelled { group.cancelAll() }
                if progress.scheduled < progress.planned, !Task.isCancelled {
                    progress.scheduled += 1
                    let ordinal = progress.scheduled
                    group.addTask { await grpcBurstRequest(ordinal) }
                }
                onProgress(progress)
            }
        }
        progress.running = false
        progress.cancelled = Task.isCancelled
        onProgress(progress)
    }

    static func wsEcho(_ text: String) async throws -> String {
        var comps = URLComponents(url: try url("/api/ws"), resolvingAgainstBaseURL: false)!
        comps.scheme = comps.scheme == "https" ? "wss" : "ws"
        let task = try session.get().webSocketTask(with: comps.url!)
        task.resume()
        defer { task.cancel(with: .normalClosure, reason: nil) }
        try await task.send(.string(text))
        switch try await task.receive() {
        case .string(let s): return s
        case .data(let d): return String(decoding: d, as: UTF8.self)
        @unknown default: return ""
        }
    }

    enum BodyFixture: String, CaseIterable {
        case ascii, binary
        private static let asciiPattern = Array("0123456789abcdef\n".utf8)
        var label: String { self == .ascii ? "Large body" : "Binary body" }
        func byte(at offset: Int) -> UInt8 {
            self == .ascii ? Self.asciiPattern[offset % 17] : UInt8(offset & 255)
        }
    }

    struct BodyFixtureResult { let summary: String; let facts: String }

    static func bodyFixture(_ fixture: BodyFixture) async throws -> BodyFixtureResult {
        let expectedBytes = 3 * 1024 * 1024
        let target = try url("/api/body/" + fixture.rawValue)
        let (bytes, response) = try await session.get().bytes(from: target)
        guard let response = response as? HTTPURLResponse else { throw URLError(.badServerResponse) }
        var hash = SHA256()
        var block = Data()
        var received = 0
        var firstMismatch: Int?
        for try await byte in bytes {
            try Task.checkCancellation()
            if firstMismatch == nil && byte != fixture.byte(at: received) { firstMismatch = received }
            received += 1
            block.append(byte)
            if block.count == 16 * 1024 { hash.update(data: block); block.removeAll(keepingCapacity: true) }
        }
        try Task.checkCancellation()
        hash.update(data: block)
        let sha256 = hash.finalize().map { String(format: "%02x", $0) }.joined()
        let headerHash = response.value(forHTTPHeaderField: "X-Lab-Body-SHA256")
        let pattern = response.value(forHTTPHeaderField: "X-Lab-Body-Pattern")
        let fixtureLength = response.value(forHTTPHeaderField: "X-Lab-Body-Length").flatMap(Int.init)
        let lengthHeader = response.value(forHTTPHeaderField: "Content-Length")
        let length = lengthHeader.flatMap(Int.init)
        let transfer = response.value(forHTTPHeaderField: "Transfer-Encoding")
        // URLSession exposes headers, not the negotiated HTTP version. Missing
        // transfer metadata cannot overturn independently verified body bytes.
        let framingVerification: String
        if fixture == .ascii {
            framingVerification = lengthHeader == nil ? "unknown" : (length == expectedBytes && transfer == nil ? "matched" : "mismatch")
        } else {
            framingVerification = lengthHeader == nil && transfer == nil ? "unknown" :
                (lengthHeader == nil && transfer?.lowercased() == "chunked" ? "matched" : "mismatch")
        }
        let bodyComplete = received == expectedBytes && firstMismatch == nil
        let complete = response.statusCode == 200 && bodyComplete && fixtureLength == expectedBytes &&
            pattern == fixture.rawValue && headerHash == sha256
        let facts: [String: Any] = ["pattern": fixture.rawValue, "url": target.absoluteString,
            "status": response.statusCode, "expectedBytes": expectedBytes, "receivedBytes": received,
            "contentLengthHeader": lengthHeader as Any? ?? NSNull(), "transferEncoding": transfer as Any? ?? NSNull(),
            "framingVerification": framingVerification, "bodyComplete": bodyComplete,
            "fixtureLength": fixtureLength as Any? ?? NSNull(), "sha256": sha256,
            "headerSha256": headerHash as Any? ?? NSNull(), "headerPattern": pattern as Any? ?? NSNull(),
            "firstMismatch": firstMismatch as Any? ?? NSNull(), "eofObserved": true, "complete": complete]
        return BodyFixtureResult(summary: complete ? "\(fixture.label): \(received) bytes, SHA-256 \(sha256)" : "\(fixture.label): mismatch",
            facts: String(decoding: try JSONSerialization.data(withJSONObject: facts, options: [.sortedKeys]), as: UTF8.self))
    }

    struct SseResult { let doneObserved: Bool; let eofObserved: Bool }

    /// Streams /api/sse; onTick runs on the main actor for every `event: tick`.
    @discardableResult
    static func sse(_ path: String, onTick: @MainActor @escaping (String) -> Void) async throws -> SseResult {
        let (bytes, res) = try await session.get().bytes(from: url(path))
        guard (res as? HTTPURLResponse)?.statusCode == 200 else { throw URLError(.badServerResponse) }
        var event = "message"
        var done = false
        for try await line in bytes.lines {
            try Task.checkCancellation()
            if line.hasPrefix("event: ") { event = String(line.dropFirst(7)) }
            else if line.hasPrefix("data: "), event == "tick" { let d = String(line.dropFirst(6)); await onTick(d) }
            else if line == "data: done", event == "done" { done = true }
            // AsyncLineSequence skips blank lines, so reset after each data line.
            if line.hasPrefix("data: ") { event = "message" }
        }
        try Task.checkCancellation()
        return SseResult(doneObserved: done, eofObserved: true)
    }
}
