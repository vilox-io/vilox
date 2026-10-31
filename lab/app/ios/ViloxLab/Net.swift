import Foundation

/// Lab network client. Every request carries X-Lab-Client and X-Lab-Run.
///
/// Known gap: URLSession negotiates HTTP/2 only over TLS, so the cleartext
/// lab/server cannot be reached over h2c from iOS. The HTTP/2 screen shows the
/// protocol the server actually saw and gRPC reports an error until the Lab
/// server gains a TLS listener.
enum Net {
    static let session: URLSession = {
        let c = URLSessionConfiguration.ephemeral
        c.httpAdditionalHeaders = ["X-Lab-Client": "ios", "X-Lab-Run": LabConfig.run]
        c.requestCachePolicy = .reloadIgnoringLocalCacheData
        return URLSession(configuration: c)
    }()

    static func url(_ path: String) -> URL { URL(string: LabConfig.server + path)! }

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

    /// Unary /vilox.lab.v1.Lab/Echo, hand-framed EchoRequest{string message = 1}.
    static func grpcEcho(_ message: String) async throws -> String {
        let text = Array(message.utf8)
        var msg: [UInt8] = [0x0A]
        var n = text.count
        while n >= 0x80 { msg.append(UInt8(n & 0x7F) | 0x80); n >>= 7 }
        msg.append(UInt8(n)); msg += text
        let len = UInt32(msg.count)
        var frame: [UInt8] = [0, UInt8(len >> 24 & 0xFF), UInt8(len >> 16 & 0xFF), UInt8(len >> 8 & 0xFF), UInt8(len & 0xFF)]
        frame += msg
        var req = URLRequest(url: url("/vilox.lab.v1.Lab/Echo"))
        req.httpMethod = "POST"
        req.setValue("application/grpc", forHTTPHeaderField: "Content-Type")
        req.setValue("trailers", forHTTPHeaderField: "TE")
        req.httpBody = Data(frame)
        let (data, res) = try await session.data(for: req)
        let status = (res as? HTTPURLResponse)?.value(forHTTPHeaderField: "grpc-status")
        guard status == "0", data.count > 5 else { throw URLError(.badServerResponse) }
        return decodeStringField1(Array(data.dropFirst(5)))
    }

    static func decodeStringField1(_ b: [UInt8]) -> String {
        var i = 0, out = ""
        func varint() -> Int { var shift = 0, r = 0; while i < b.count { let c = Int(b[i]); i += 1; r |= (c & 0x7F) << shift; if c < 0x80 { break }; shift += 7 }; return r }
        while i < b.count {
            let tag = varint()
            switch tag & 7 {
            case 0: _ = varint()
            case 1: i += 8
            case 5: i += 4
            case 2:
                let l = varint()
                guard i + l <= b.count else { return out }
                if tag >> 3 == 1 { out = String(decoding: b[i..<i + l], as: UTF8.self) }
                i += l
            default: return out
            }
        }
        return out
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
