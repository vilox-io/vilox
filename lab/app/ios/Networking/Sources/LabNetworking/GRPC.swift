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
    case proxyConnectFailed(String)
    public var errorDescription: String? {
        switch self {
        case .invalidResponse(let reason): return "LAB_GRPC_INVALID_RESPONSE: " + reason
        case .status(let status, let message, _): return "grpc-status \(status): \(message)"
        case .truncated: return "LAB_GRPC_TRUNCATED"
        case .timeout: return "LAB_GRPC_TIMEOUT"
        case .proxyConnectFailed(let statusLine): return "LAB_GRPC_PROXY_CONNECT_FAILED: " + statusLine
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
        try echoReply().message
    }

    public func echoReply() throws -> LabEchoReply {
        guard status == 0 else { throw LabGRPCError.status(status, statusMessage, trailers) }
        let bytes = Array(body)
        guard bytes.count >= 5, bytes[0] == 0 else { throw LabGRPCError.invalidResponse("missing or compressed unary message") }
        let length = bytes[1...4].reduce(UInt32(0)) { $0 << 8 | UInt32($1) }
        guard Int(length) == bytes.count - 5 else { throw LabGRPCError.invalidResponse("unary frame length") }
        return try LabEchoReply.decode(Array(bytes.dropFirst(5)))
    }
}

// Mirrors the canonical lab/proto/lab.proto. nil represents actual wire absence.
public struct LabEchoChild: Sendable {
    public var label: String?
    public var retained = ""
    public var stable = ""
}

public enum LabEchoSelection: Sendable {
    case selected(LabEchoChild)
    case alternate(String)
}

public struct LabEchoReply: Sendable {
    public var message = ""
    public var count: Int64 = 0
    public var explicitEmpty: String?
    public var selection: LabEchoSelection?
    public var child: LabEchoChild?

    fileprivate static func decode(_ bytes: [UInt8]) throws -> LabEchoReply {
        var reader = EchoProtoReader(bytes: bytes)
        var reply = LabEchoReply()
        while reader.hasNext {
            let tag = try reader.tag()
            switch tag.field {
            case 1: reply.message = try reader.string(tag)
            case 2: reply.count = Int64(bitPattern: try reader.int64(tag))
            case 3: reply.explicitEmpty = try reader.string(tag)
            case 4:
                // Same message member merges; a different active oneof member is replaced.
                let previous: LabEchoChild
                if case .selected(let child) = reply.selection { previous = child }
                else { previous = LabEchoChild() }
                reply.selection = .selected(try decodeChild(reader.message(tag), previous: previous))
            case 5: reply.selection = .alternate(try reader.string(tag))
            case 6: reply.child = try decodeChild(reader.message(tag), previous: reply.child ?? LabEchoChild())
            default: try reader.skip(tag)
            }
        }
        return reply
    }

    private static func decodeChild(_ bytes: [UInt8], previous: LabEchoChild) throws -> LabEchoChild {
        var reader = EchoProtoReader(bytes: bytes)
        var child = previous
        while reader.hasNext {
            let tag = try reader.tag()
            switch tag.field {
            case 1: child.label = try reader.string(tag)
            case 2: child.retained = try reader.string(tag)
            case 3: child.stable = try reader.string(tag)
            default: try reader.skip(tag)
            }
        }
        return child
    }
}

private struct EchoProtoReader {
    struct Tag { let field: Int; let wire: UInt64 }
    let bytes: [UInt8]
    private var offset = 0
    init(bytes: [UInt8]) { self.bytes = bytes }
    var hasNext: Bool { offset < bytes.count }

    mutating func tag() throws -> Tag {
        let value = try varint(), field = value >> 3
        guard field > 0, field <= 0x1FFFFFFF else { throw LabGRPCError.invalidResponse("protobuf field tag") }
        return Tag(field: Int(field), wire: value & 7)
    }
    mutating func int64(_ tag: Tag) throws -> UInt64 {
        try requireWire(tag, 0)
        return try varint()
    }
    mutating func string(_ tag: Tag) throws -> String {
        guard let value = String(bytes: try message(tag), encoding: .utf8) else {
            throw LabGRPCError.invalidResponse("protobuf UTF-8")
        }
        return value
    }
    mutating func message(_ tag: Tag) throws -> [UInt8] {
        try requireWire(tag, 2)
        let length = try varint()
        guard length <= UInt64(bytes.count - offset) else { throw LabGRPCError.truncated }
        let end = offset + Int(length)
        defer { offset = end }
        return Array(bytes[offset..<end])
    }
    mutating func skip(_ tag: Tag) throws {
        switch tag.wire {
        case 0: _ = try varint()
        case 1: try advance(8)
        case 2: _ = try message(tag)
        case 5: try advance(4)
        default: throw LabGRPCError.invalidResponse("protobuf wire type")
        }
    }
    private func requireWire(_ tag: Tag, _ wire: UInt64) throws {
        guard tag.wire == wire else { throw LabGRPCError.invalidResponse("wire type for protobuf field \(tag.field)") }
    }
    private mutating func advance(_ count: Int) throws {
        guard count <= bytes.count - offset else { throw LabGRPCError.truncated }
        offset += count
    }
    private mutating func varint() throws -> UInt64 {
        var value: UInt64 = 0
        for shift in stride(from: 0, to: 70, by: 7) {
            guard hasNext else { throw LabGRPCError.truncated }
            let byte = bytes[offset]; offset += 1
            guard shift != 63 || byte <= 1 else { throw LabGRPCError.invalidResponse("protobuf varint overflow") }
            value |= UInt64(byte & 127) << shift
            if byte < 128 { return value }
        }
        throw LabGRPCError.invalidResponse("protobuf varint")
    }
}

/// The official NIO HTTP/2 stack owns framing, HPACK, stream state and flow
/// control. This adapter owns just one unary RPC and its final metadata.
public enum LabGRPC {
    private static let group = NIOTSEventLoopGroup(loopCount: 1)

    public static func echo(url: URL, message: String, headers: [String: String], fixtureTLS: LabFixtureTLS? = nil,
                            proxy: String? = nil) async throws -> LabGRPCResponse {
        guard ["http", "https"].contains(url.scheme), let host = url.host else { throw URLError(.badURL) }
        let secure = url.scheme == "https", port = url.port ?? (secure ? 443 : 80)
        let deadline = NIODeadline.now() + .seconds(10)
        var cleanups: [() -> Void] = []
        let connection: Channel
        if let proxy, !proxy.isEmpty {
            guard let endpoint = ProxyEndpoint(proxy) else {
                throw LabGRPCError.proxyConnectFailed("invalid proxy \(proxy)")
            }
            connection = try await connectThroughProxy(endpoint, url: url, host: host, port: port,
                secure: secure, fixtureTLS: fixtureTLS, cleanups: &cleanups)
        } else {
            connection = try await connectDirect(url: url, host: host, port: port, secure: secure,
                fixtureTLS: fixtureTLS)
        }
        defer { connection.close(promise: nil); cleanups.forEach { $0() } }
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

    private struct ProxyEndpoint {
        let host: String
        let port: Int

        init?(_ raw: String) {
            guard let colon = raw.lastIndex(of: ":") else { return nil }
            let host = String(raw[..<colon])
            guard !host.isEmpty, let port = Int(raw[raw.index(after: colon)...]), (1...65535).contains(port) else {
                return nil
            }
            self.host = host
            self.port = port
        }
    }

    private static func bootstrap(secure: Bool, url: URL, host: String,
                                  fixtureTLS: LabFixtureTLS?) throws -> NIOTSConnectionBootstrap {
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
        return bootstrap
    }

    private static func addHTTP2(_ channel: Channel, secure: Bool) -> EventLoopFuture<Void> {
        let validation = secure ? channel.pipeline.addHandler(RequireHTTP2()) : channel.eventLoop.makeSucceededVoidFuture()
        return validation.flatMap {
            channel.configureHTTP2Pipeline(mode: .client, inboundStreamInitializer: nil).map { _ in () }
        }
    }

    private static func connectDirect(url: URL, host: String, port: Int, secure: Bool,
                                      fixtureTLS: LabFixtureTLS?) async throws -> Channel {
        try await bootstrap(secure: secure, url: url, host: host, fixtureTLS: fixtureTLS)
            .channelInitializer { addHTTP2($0, secure: secure) }
            .connect(host: host, port: port).get()
    }

    private static func connectThroughProxy(_ proxy: ProxyEndpoint, url: URL, host: String, port: Int, secure: Bool,
                                            fixtureTLS: LabFixtureTLS?, cleanups: inout [() -> Void]) async throws -> Channel {
        let connected = group.next().makePromise(of: Void.self)
        let tunnel = try await bootstrap(secure: false, url: url, host: host, fixtureTLS: nil)
            .channelInitializer { channel in
                channel.pipeline.addHandler(ProxyConnectHandler(authority: "\(host):\(port)", promise: connected))
            }
            .connect(host: proxy.host, port: proxy.port).get()
        do {
            try await connected.futureResult.get()
            if !secure {
                try await addHTTP2(tunnel, secure: false).get()
                return tunnel
            }
            // Network.framework applies TLS when the connection is created and
            // cannot upgrade an established CONNECT tunnel. The target TLS leg
            // is therefore bridged over loopback through the same TLS options
            // and HTTP/2 pipeline as the direct path; SNI, ALPN and hostname
            // verification remain the target origin's.
            let (connection, closeBridge) = try await bridge(tunnel, url: url, host: host, fixtureTLS: fixtureTLS)
            cleanups.append(closeBridge)
            return connection
        } catch {
            tunnel.close(promise: nil)
            throw error
        }
    }

    private static func bridge(_ tunnel: Channel, url: URL, host: String,
                               fixtureTLS: LabFixtureTLS?) async throws -> (Channel, () -> Void) {
        let toTarget = TunnelRelay()
        let toProxy = TunnelRelay()
        let listener = try await NIOTSListenerBootstrap(group: group)
            .childChannelInitializer { child in
                child.pipeline.addHandler(toProxy).map {
                    toProxy.setPeer(tunnel)
                    toTarget.setPeer(child)
                }
            }
            .bind(host: "127.0.0.1", port: 0).get()
        guard let localPort = listener.localAddress?.port else {
            listener.close(promise: nil)
            throw LabGRPCError.invalidResponse("loopback bridge port unavailable")
        }
        do {
            try await tunnel.eventLoop.submit { try tunnel.pipeline.syncOperations.addHandler(toTarget) }.get()
            let connection = try await bootstrap(secure: true, url: url, host: host, fixtureTLS: fixtureTLS)
                .channelInitializer { addHTTP2($0, secure: true) }
                .connect(host: "127.0.0.1", port: localPort).get()
            return (connection, {
                listener.close(promise: nil)
                tunnel.close(promise: nil)
            })
        } catch {
            listener.close(promise: nil)
            throw error
        }
    }
}

/// Performs the HTTP CONNECT exchange on a freshly connected proxy channel.
/// The proxy's reply is buffered until the header terminator, then the handler
/// removes itself and completes the promise with the observed status.
private final class ProxyConnectHandler: ChannelInboundHandler, RemovableChannelHandler, @unchecked Sendable {
    typealias InboundIn = ByteBuffer
    private let authority: String
    private let promise: EventLoopPromise<Void>
    private var response = ""
    private var finished = false

    init(authority: String, promise: EventLoopPromise<Void>) {
        self.authority = authority
        self.promise = promise
    }

    func channelActive(context: ChannelHandlerContext) {
        var buffer = context.channel.allocator.buffer(capacity: 128)
        buffer.writeString("CONNECT \(authority) HTTP/1.1\r\nHost: \(authority)\r\n\r\n")
        context.write(NIOAny(buffer), promise: nil)
        context.flush()
        context.fireChannelActive()
    }

    func channelRead(context: ChannelHandlerContext, data: NIOAny) {
        guard !finished else { return }
        response += String(decoding: unwrapInboundIn(data).readableBytesView, as: UTF8.self)
        guard let terminator = response.range(of: "\r\n\r\n") else { return }
        finished = true
        let statusLine = response[..<terminator.lowerBound]
            .split(separator: "\r\n", maxSplits: 1, omittingEmptySubsequences: false)
            .first.map(String.init) ?? ""
        context.pipeline.removeHandler(self, promise: nil)
        if statusLine.hasPrefix("HTTP/1.1 200") {
            promise.succeed(())
        } else {
            promise.fail(LabGRPCError.proxyConnectFailed(statusLine))
            context.close(promise: nil)
        }
    }

    func errorCaught(context: ChannelHandlerContext, error: Error) {
        if !finished {
            finished = true
            promise.fail(error)
        }
        context.close(promise: nil)
    }

    func channelInactive(context: ChannelHandlerContext) {
        if !finished {
            finished = true
            promise.fail(LabGRPCError.proxyConnectFailed("connection closed before CONNECT response"))
        }
        context.fireChannelInactive()
    }
}

/// Copies tunnel bytes to the other side of the loopback bridge.
private final class TunnelRelay: ChannelInboundHandler, @unchecked Sendable {
    typealias InboundIn = ByteBuffer
    private let lock = NSLock()
    private var peer: Channel?
    private var pending: [ByteBuffer] = []

    func setPeer(_ channel: Channel) {
        lock.lock()
        peer = channel
        for buffer in pending { channel.writeAndFlush(buffer, promise: nil) }
        pending.removeAll()
        lock.unlock()
    }

    func channelRead(context: ChannelHandlerContext, data: NIOAny) {
        let buffer = unwrapInboundIn(data)
        lock.lock()
        if let peer {
            peer.writeAndFlush(buffer, promise: nil)
        } else {
            pending.append(buffer)
        }
        lock.unlock()
    }

    func errorCaught(context: ChannelHandlerContext, error: Error) {
        lock.lock()
        let peer = self.peer
        lock.unlock()
        peer?.close(promise: nil)
        context.close(promise: nil)
    }

    func channelInactive(context: ChannelHandlerContext) {
        lock.lock()
        let peer = self.peer
        lock.unlock()
        peer?.close(promise: nil)
        context.fireChannelInactive()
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
