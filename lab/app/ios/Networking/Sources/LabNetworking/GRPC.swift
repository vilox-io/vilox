import Foundation
import Network
import Security
import NIOCore
import NIOHTTP1
import NIOHTTP2
import NIOTLS
import NIOTransportServices

public enum LabGRPCError: Error, LocalizedError {
    case invalidResponse(String)
    case status(Int, String, [String: [String]])
    case truncated
    case timeout
    public var errorDescription: String? {
        switch self {
        case .invalidResponse(let reason): return "LAB_GRPC_INVALID_RESPONSE: " + reason
        case .status(let status, let message, _): return "grpc-status \(status): \(message)"
        case .truncated: return "LAB_GRPC_TRUNCATED"
        case .timeout: return "LAB_GRPC_TIMEOUT"
        }
    }
}

public struct LabGRPCResponse: Sendable {
    public let headers: [String: [String]]
    public let trailers: [String: [String]]
    public let status: Int
    public let statusMessage: String
    public let body: Data

    public func echoMessage() throws -> String {
        guard status == 0 else { throw LabGRPCError.status(status, statusMessage, trailers) }
        let bytes = Array(body)
        guard bytes.count >= 5, bytes[0] == 0 else { throw LabGRPCError.invalidResponse("missing or compressed unary message") }
        let length = bytes[1...4].reduce(UInt32(0)) { $0 << 8 | UInt32($1) }
        guard Int(length) == bytes.count - 5 else { throw LabGRPCError.invalidResponse("unary frame length") }
        var offset = 5, message = ""
        func varint() throws -> UInt64 {
            var value: UInt64 = 0
            for shift in stride(from: 0, to: 70, by: 7) {
                guard offset < bytes.count else { throw LabGRPCError.truncated }
                let byte = bytes[offset]; offset += 1
                guard shift != 63 || byte <= 1 else { throw LabGRPCError.invalidResponse("protobuf varint overflow") }
                value |= UInt64(byte & 127) << shift
                if byte < 128 { return value }
            }
            throw LabGRPCError.invalidResponse("protobuf varint")
        }
        while offset < bytes.count {
            let tag = try varint()
            guard tag >> 3 > 0 else { throw LabGRPCError.invalidResponse("protobuf field zero") }
            var skip = 0
            switch tag & 7 {
            case 0: _ = try varint()
            case 1: skip = 8
            case 5: skip = 4
            case 2:
                let count = try varint()
                guard count <= UInt64(bytes.count - offset) else { throw LabGRPCError.truncated }
                skip = Int(count)
                if tag >> 3 == 1 {
                    guard let text = String(bytes: bytes[offset..<offset + skip], encoding: .utf8) else { throw LabGRPCError.invalidResponse("protobuf UTF-8") }
                    message = text
                }
            default: throw LabGRPCError.invalidResponse("protobuf wire type")
            }
            guard skip <= bytes.count - offset else { throw LabGRPCError.truncated }
            offset += skip
        }
        return message
    }
}

/// The official NIO HTTP/2 stack owns framing, HPACK, stream state and flow
/// control. This adapter owns just one unary RPC and its final metadata.
public enum LabGRPC {
    private static let group = NIOTSEventLoopGroup(loopCount: 1)

    public static func echo(url: URL, message: String, headers: [String: String], fixtureTLS: LabFixtureTLS? = nil) async throws -> LabGRPCResponse {
        guard ["http", "https"].contains(url.scheme), let host = url.host else { throw URLError(.badURL) }
        let secure = url.scheme == "https", port = url.port ?? (secure ? 443 : 80)
        let deadline = NIODeadline.now() + .seconds(10)
        var bootstrap = NIOTSConnectionBootstrap(group: group).connectTimeout(.seconds(10))
            .channelOption(NIOTSChannelOptions.waitForActivity, value: false)
        if secure {
            let tls = NWProtocolTLS.Options()
            sec_protocol_options_add_tls_application_protocol(tls.securityProtocolOptions, "h2")
            sec_protocol_options_set_tls_server_name(tls.securityProtocolOptions, host)
            if let fixtureTLS { try fixtureTLS.configure(tls, url: url) }
            bootstrap = bootstrap.tlsOptions(tls)
        } else if fixtureTLS != nil {
            throw LabFixtureTLSError.originMismatch
        }
        let connection = try await bootstrap.channelInitializer { channel in
            let validation = secure ? channel.pipeline.addHandler(RequireHTTP2()) : channel.eventLoop.makeSucceededVoidFuture()
            return validation.flatMap {
                channel.configureHTTP2Pipeline(mode: .client, inboundStreamInitializer: nil).map { _ in () }
            }
        }.connect(host: host, port: port).get()
        defer { connection.close(promise: nil) }
        return try await withTaskCancellationHandler(operation: {
            try Task.checkCancellation()
            let response = connection.eventLoop.makePromise(of: LabGRPCResponse.self)
            let handler = UnaryResponse(response)
            do {
                let stream = try await connection.eventLoop.flatSubmit {
                    do {
                        let multiplexer = try connection.pipeline.syncOperations.handler(type: HTTP2StreamMultiplexer.self)
                        return multiplexer.createStreamChannel { stream in
                            do {
                                try stream.pipeline.syncOperations.addHandlers(
                                    HTTP2FramePayloadToHTTP1ClientCodec(httpProtocol: secure ? .https : .http), handler)
                                return stream.eventLoop.makeSucceededVoidFuture()
                            } catch { return stream.eventLoop.makeFailedFuture(error) }
                        }
                    } catch { return connection.eventLoop.makeFailedFuture(error) }
                }.get()
                let timeout = stream.eventLoop.scheduleTask(deadline: deadline) {
                    handler.finish(.failure(LabGRPCError.timeout)); connection.close(promise: nil)
                }
                defer { timeout.cancel() }
                try Task.checkCancellation()
                var requestHeaders = HTTPHeaders(headers.map { ($0.key, $0.value) })
                requestHeaders.replaceOrAdd(name: "host", value: url.port == nil ? host : "\(host):\(port)")
                requestHeaders.replaceOrAdd(name: "content-type", value: "application/grpc")
                requestHeaders.replaceOrAdd(name: "te", value: "trailers")
                var uri = url.path.isEmpty ? "/" : url.path
                if let query = url.query { uri += "?" + query }
                let head = HTTPRequestHead(version: .http2, method: .POST, uri: uri, headers: requestHeaders)
                var payload = stream.allocator.buffer(capacity: message.utf8.count + 16)
                payload.writeInteger(UInt8(10))
                var length = message.utf8.count
                while length >= 128 { payload.writeInteger(UInt8(length & 127) | 128); length >>= 7 }
                payload.writeInteger(UInt8(length)); payload.writeString(message)
                guard let size = UInt32(exactly: payload.readableBytes) else { throw LabGRPCError.invalidResponse("request too large") }
                var frame = stream.allocator.buffer(capacity: payload.readableBytes + 5)
                frame.writeInteger(UInt8(0)); frame.writeInteger(size); frame.writeBuffer(&payload)
                stream.write(HTTPClientRequestPart.head(head), promise: nil)
                stream.write(HTTPClientRequestPart.body(.byteBuffer(frame)), promise: nil)
                try await stream.writeAndFlush(HTTPClientRequestPart.end(nil)).get()
                return try await response.futureResult.get()
            } catch {
                handler.finish(.failure(error)); throw error
            }
        }, onCancel: { connection.close(promise: nil) })
    }
}

private final class RequireHTTP2: ChannelInboundHandler {
    typealias InboundIn = ByteBuffer
    func userInboundEventTriggered(context: ChannelHandlerContext, event: Any) {
        if let event = event as? TLSUserEvent, case .handshakeCompleted(let negotiated) = event, negotiated != "h2" {
            context.fireErrorCaught(LabGRPCError.invalidResponse("TLS did not negotiate h2")); context.close(promise: nil)
            return
        }
        context.fireUserInboundEventTriggered(event)
    }
}

private final class UnaryResponse: ChannelInboundHandler, @unchecked Sendable {
    typealias InboundIn = HTTPClientResponsePart
    private let promise: EventLoopPromise<LabGRPCResponse>
    private var head: HTTPResponseHead?
    private var bytes = Data()
    private var completed = false
    init(_ promise: EventLoopPromise<LabGRPCResponse>) { self.promise = promise }
    func finish(_ result: Result<LabGRPCResponse, Error>) {
        guard promise.futureResult.eventLoop.inEventLoop else {
            promise.futureResult.eventLoop.execute { self.finish(result) }; return
        }
        guard !completed else { return }; completed = true
        promise.completeWith(result)
    }
    func channelRead(context: ChannelHandlerContext, data: NIOAny) {
        switch unwrapInboundIn(data) {
        case .head(let head): if head.status.code >= 200 { self.head = head }
        case .body(let buffer): bytes.append(contentsOf: buffer.readableBytesView)
        case .end(let final):
            do {
                guard let head, head.status.code == 200,
                      head.headers.first(name: "content-type")?.split(separator: ";").first == "application/grpc" else {
                    throw LabGRPCError.invalidResponse("HTTP status or content-type")
                }
                // A trailers-only response carries final metadata in its
                // initial HEADERS block. DATA responses require real trailers.
                let trailers = final ?? (bytes.isEmpty ? head.headers : HTTPHeaders())
                let statuses = trailers["grpc-status"]
                guard statuses.count == 1, let raw = statuses.first,
                      raw == "0" || raw.first != "0" && !raw.isEmpty && raw.utf8.allSatisfy({ (48...57).contains($0) }),
                      let status = Int(raw) else { throw LabGRPCError.invalidResponse("grpc-status unavailable or invalid") }
                let rawMessage = trailers.first(name: "grpc-message") ?? ""
                finish(.success(LabGRPCResponse(headers: fields(head.headers), trailers: fields(trailers), status: status,
                    statusMessage: rawMessage.removingPercentEncoding ?? rawMessage, body: bytes)))
            } catch { finish(.failure(error)) }
        }
    }
    private func fields(_ headers: HTTPHeaders) -> [String: [String]] {
        headers.reduce(into: [:]) { $0[$1.name.lowercased(), default: []].append($1.value) }
    }
    func errorCaught(context: ChannelHandlerContext, error: Error) { finish(.failure(error)); context.close(promise: nil) }
    func channelInactive(context: ChannelHandlerContext) { finish(.failure(LabGRPCError.truncated)); context.fireChannelInactive() }
}
