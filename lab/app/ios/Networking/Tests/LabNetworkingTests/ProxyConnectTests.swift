import XCTest
import NIOCore
import NIOPosix
@testable import LabNetworking

final class ProxyConnectTests: XCTestCase {
    func testProxyConnectForbiddenFails() async throws {
        let group = MultiThreadedEventLoopGroup(numberOfThreads: 1)
        defer { XCTAssertNoThrow(try group.syncShutdownGracefully()) }
        let server = try await ServerBootstrap(group: group)
            .childChannelInitializer { channel in channel.pipeline.addHandler(RejectedProxy()) }
            .bind(host: "127.0.0.1", port: 0).get()
        defer { server.close(promise: nil) }
        let port = try XCTUnwrap(server.localAddress?.port)
        let url = try XCTUnwrap(URL(string: "https://lab.vilox.test:9443/vilox.lab.v1.Lab/Echo"))
        do {
            _ = try await LabGRPC.echo(url: url, message: "proxy", headers: [:], proxy: "127.0.0.1:\(port)")
            XCTFail("a rejected CONNECT must fail the call")
        } catch LabGRPCError.proxyConnectFailed(let statusLine) {
            XCTAssertTrue(statusLine.contains("403"), statusLine)
        }
    }
}

private final class RejectedProxy: ChannelInboundHandler {
    typealias InboundIn = ByteBuffer

    func channelRead(context: ChannelHandlerContext, data: NIOAny) {
        _ = unwrapInboundIn(data)
        var buffer = context.channel.allocator.buffer(capacity: 32)
        buffer.writeString("HTTP/1.1 403 Forbidden\r\n\r\n")
        context.writeAndFlush(NIOAny(buffer)).flatMap { context.close() }.whenFailure { _ in }
    }
}
