import XCTest
import Network
import Security
@testable import LabNetworking

final class GRPCTests: XCTestCase {
    private func endpoint(_ path: String, secure: Bool = false) throws -> URL {
        let key = secure ? "LAB_GRPC_TEST_TLS" : "LAB_GRPC_TEST_ORIGIN"
        return try XCTUnwrap(URL(string: XCTUnwrap(ProcessInfo.processInfo.environment[key]) + path))
    }
    private func call(_ path: String, message: String = "真实 echo 🐈 e\u{301}") async throws -> LabGRPCResponse {
        try await LabGRPC.echo(url: endpoint(path), message: message,
            headers: ["X-Lab-Client": "ios", "X-Lab-Run": "loopback", "X-Lab-Server-Instance": "fixture"])
    }
    private func trustedCall(_ path: String, message: String = "TLS 真实 echo 🐈") async throws -> LabGRPCResponse {
        let url = try endpoint(path, secure: true)
        return try await LabGRPC.echo(url: url, message: message,
            headers: ["X-Lab-Client": "ios", "X-Lab-Run": "loopback", "X-Lab-Server-Instance": "fixture"],
            fixtureTLS: fixture(url: url))
    }
    private func fixture(url: URL, wrongCA: Bool = false) throws -> LabFixtureTLS {
        let env = ProcessInfo.processInfo.environment
        let ca = try Data(contentsOf: URL(fileURLWithPath: XCTUnwrap(env[wrongCA ? "LAB_GRPC_TEST_WRONG_CA_FILE" : "LAB_GRPC_TEST_CA_FILE"])))
        let components = try XCTUnwrap(URLComponents(url: url, resolvingAgainstBaseURL: false))
        let origin = try XCTUnwrap(URL(string: "https://\(XCTUnwrap(components.host)):\(components.port ?? 443)"))
        return try LabFixtureTLS(origin: origin, caDER: ca,
            caSHA256: XCTUnwrap(env[wrongCA ? "LAB_GRPC_TEST_WRONG_CA_HASH" : "LAB_GRPC_TEST_CA_HASH"]))
    }
    func testTrustedTLSFinalMetadataAndFragmentedLargeBody() async throws {
        let response = try await trustedCall("/normal")
        XCTAssertEqual(try response.echoMessage(), "TLS 真实 echo 🐈")
        XCTAssertEqual(response.trailers["grpc-status"], ["0"])
        XCTAssertNil(response.headers["grpc-status"])
        XCTAssertEqual(response.trailers["x-repeat"], ["first", "second"])
        let message = String(repeating: "TLS flow 🐈 ", count: 30_000)
        let large = try await trustedCall("/large", message: message)
        XCTAssertEqual(try large.echoMessage(), message)
    }
    func testTrustedTLSNonzeroTrailersOnlyAndTruncation() async throws {
        for path in ["/nonzero", "/trailers-only"] {
            let response = try await trustedCall(path)
            XCTAssertEqual(response.status, 7)
            XCTAssertThrowsError(try response.echoMessage())
        }
        for path in ["/truncated", "/missing-status"] {
            do { _ = try await trustedCall(path); XCTFail("incomplete TLS RPC succeeded: \(path)") } catch {}
        }
    }
    func testTrustedTLSWrongCAAndHostnameAreRejectedByTLS() async throws {
        for wrongCA in [true, false] {
            var components = try XCTUnwrap(URLComponents(url: endpoint("/normal", secure: true), resolvingAgainstBaseURL: false))
            if !wrongCA { components.host = "localhost" }
            let url = try XCTUnwrap(components.url)
            do {
                _ = try await LabGRPC.echo(url: url, message: "reject", headers: [:], fixtureTLS: fixture(url: url, wrongCA: wrongCA))
                XCTFail("wrong CA/hostname succeeded")
            } catch {
                guard let network = error as? NWError, case .tls = network else {
                    return XCTFail("must be an actual TLS verification failure, got \(error)")
                }
            }
        }
    }
    func testProductionLabTLSH2UnaryAndURLSessionStreaming() async throws {
        let env = ProcessInfo.processInfo.environment
        let origin = try XCTUnwrap(env["LAB_GRPC_TEST_BACKEND_TLS"])
        let instance = try XCTUnwrap(env["LAB_GRPC_TEST_BACKEND_INSTANCE"])
        let base = try XCTUnwrap(URL(string: origin))
        let anchor = try fixture(url: base)
        let configuration = URLSessionConfiguration.ephemeral
        configuration.httpAdditionalHeaders = ["X-Lab-Client": "ios", "X-Lab-Server-Instance": instance]
        let session = anchor.session(configuration: configuration)
        defer { session.invalidateAndCancel() }
        var request = URLRequest(url: base.appendingPathComponent("api/proto"))
        request.setValue("ios", forHTTPHeaderField: "X-Lab-Client")
        request.setValue(instance, forHTTPHeaderField: "X-Lab-Server-Instance")
        let (data, _) = try await session.data(for: request)
        XCTAssertEqual((try JSONSerialization.jsonObject(with: data) as? [String: String])?["proto"], "HTTP/2.0")
        let response = try await LabGRPC.echo(url: base.appendingPathComponent("vilox.lab.v1.Lab/Echo"),
            message: "Go生产 TLS 🐈", headers: ["X-Lab-Client": "ios", "X-Lab-Server-Instance": instance], fixtureTLS: anchor)
        XCTAssertEqual(try response.echoMessage(), "Go生产 TLS 🐈")
        XCTAssertEqual(response.trailers["grpc-status"], ["0"])
        request.url = base.appendingPathComponent("api/sse")
        let (bytes, _) = try await session.bytes(for: request)
        var event = "message", ticks: [String] = [], done = false
        for try await line in bytes.lines {
            if line.hasPrefix("event: ") { event = String(line.dropFirst(7)) }
            if line.hasPrefix("data: ") {
                if event == "tick" { ticks.append(String(line.dropFirst(6))) }
                if event == "done" { done = line == "data: done" }
                event = "message"
            }
        }
        XCTAssertEqual(ticks, ["tick-1", "tick-2", "tick-3"])
        XCTAssertTrue(done)
        var websocketURL = try XCTUnwrap(URLComponents(url: base.appendingPathComponent("api/ws"), resolvingAgainstBaseURL: false))
        websocketURL.scheme = "wss"
        let websocket = session.webSocketTask(with: try XCTUnwrap(websocketURL.url))
        websocket.resume()
        defer { websocket.cancel(with: .normalClosure, reason: nil) }
        try await websocket.send(.string("fixture wss 🐈"))
        guard case .string(let echoed) = try await websocket.receive() else { return XCTFail("WSS echo type changed") }
        XCTAssertEqual(echoed, "echo:fixture wss 🐈")
    }
    func testFixtureURLSessionWrongCAAndHostnameAreRejected() async throws {
        let base = try XCTUnwrap(URL(string: XCTUnwrap(ProcessInfo.processInfo.environment["LAB_GRPC_TEST_BACKEND_TLS"])))
        for wrongCA in [true, false] {
            var parts = try XCTUnwrap(URLComponents(url: base, resolvingAgainstBaseURL: false))
            if !wrongCA { parts.host = "localhost" }
            let origin = try XCTUnwrap(parts.url)
            let session = try fixture(url: origin, wrongCA: wrongCA).session(configuration: .ephemeral)
            defer { session.invalidateAndCancel() }
            do {
                _ = try await session.data(from: origin.appendingPathComponent("qa/preparation"))
                XCTFail("URLSession accepted the wrong CA/hostname")
            } catch let error as URLError {
                XCTAssertTrue([.cancelled, .userCancelledAuthentication, .secureConnectionFailed,
                    .serverCertificateUntrusted, .serverCertificateHasUnknownRoot].contains(error.code), "\(error)")
            }
        }
    }
    func testFixtureLaunchMaterialAndPlaintextRejection() async throws {
        let env = ProcessInfo.processInfo.environment
        let origin = try XCTUnwrap(env["LAB_GRPC_TEST_BACKEND_TLS"])
        let instance = try XCTUnwrap(env["LAB_GRPC_TEST_BACKEND_INSTANCE"])
        let ca = try Data(contentsOf: URL(fileURLWithPath: XCTUnwrap(env["LAB_GRPC_TEST_CA_FILE"])))
        var prepared = ["origin": origin, "instance": instance, "caDerBase64": ca.base64EncodedString(),
                        "caSha256": try XCTUnwrap(env["LAB_GRPC_TEST_CA_HASH"])]
        func raw() throws -> String { String(decoding: try JSONSerialization.data(withJSONObject: prepared), as: UTF8.self) }
        let anchor = try XCTUnwrap(LabFixtureTLS.launchArgument(raw(), instance: instance))
        XCTAssertThrowsError(try LabFixtureTLS.launchArgument(raw(), instance: "other-instance"))
        prepared["caSha256"] = String(repeating: "0", count: 64)
        XCTAssertThrowsError(try LabFixtureTLS.launchArgument(raw(), instance: instance))
        XCTAssertThrowsError(try LabFixtureTLS.launchArgument("", instance: instance))
        XCTAssertNil(try LabFixtureTLS.launchArgument(nil, instance: instance))
        let clear = try XCTUnwrap(URL(string: XCTUnwrap(env["LAB_GRPC_TEST_BACKEND_HTTP"])))
        do {
            _ = try await LabGRPC.echo(url: clear, message: "refuse plaintext", headers: [:], fixtureTLS: anchor)
            XCTFail("fixture TLS silently fell back to cleartext")
        } catch LabFixtureTLSError.originMismatch {}
    }
    func testNormalFinalMetadata() async throws {
        let response = try await call("/normal")
        XCTAssertEqual(try response.echoMessage(), "真实 echo 🐈 e\u{301}")
        XCTAssertEqual(response.status, 0)
        XCTAssertNil(response.headers["grpc-status"])
        XCTAssertEqual(response.trailers["grpc-status"], ["0"])
        XCTAssertEqual(response.trailers["x-final"], ["complete"])
        XCTAssertEqual(response.trailers["x-binary-bin"], ["AQIDBA=="])
        XCTAssertEqual(response.trailers["x-repeat"], ["first", "second"])
    }
    func testNonzeroTrailerStatus() async throws {
        let response = try await call("/nonzero")
        XCTAssertEqual(response.status, 7)
        XCTAssertEqual(response.statusMessage, "permission denied 🐈")
        XCTAssertNil(response.headers["grpc-status"])
        XCTAssertEqual(response.trailers["x-final"], ["denied"])
        XCTAssertThrowsError(try response.echoMessage()) { error in
            guard case LabGRPCError.status(7, "permission denied 🐈", let trailers) = error else {
                return XCTFail("nonzero status lost: \(error)")
            }
            XCTAssertEqual(trailers["x-final"], ["denied"])
        }
    }
    func testTrailersOnlyStatus() async throws {
        let response = try await call("/trailers-only")
        XCTAssertTrue(response.body.isEmpty)
        XCTAssertEqual(response.status, 7)
        XCTAssertEqual(response.trailers["x-final"], ["trailers-only"])
        XCTAssertThrowsError(try response.echoMessage())
    }
    func testTruncatedStreamFails() async throws {
        do { _ = try await call("/truncated"); XCTFail("RST_STREAM must not complete an RPC") }
        catch { XCTAssertFalse(error is CancellationError) }
    }
    func testMissingFinalStatusFails() async throws {
        do { _ = try await call("/missing-status"); XCTFail("missing trailers must not imply success") }
        catch { XCTAssertTrue(error.localizedDescription.contains("grpc-status"), "\(error)") }
    }
    func testTruncatedUnaryFrameFails() async throws {
        let response = try await call("/bad-length")
        XCTAssertEqual(response.status, 0)
        XCTAssertThrowsError(try response.echoMessage())
    }
    func testLargeBodyFlowControlAndFinalMetadata() async throws {
        let message = String(repeating: "flow 🐈 ", count: 40_000)
        let response = try await call("/large", message: message)
        XCTAssertEqual(try response.echoMessage(), message)
        XCTAssertEqual(response.trailers["x-large"]?.first?.count, 7_000)
    }
    func testCancellationClosesStream() async throws {
        let task = Task { try await self.call("/hold") }
        try await Task.sleep(nanoseconds: 100_000_000)
        task.cancel()
        do { _ = try await task.value; XCTFail("cancelled RPC succeeded") } catch {}
    }
    func testUntrustedTLSIsRejected() async throws {
        do {
            _ = try await LabGRPC.echo(url: endpoint("/normal", secure: true), message: "tls", headers: [:])
            XCTFail("untrusted certificate accepted")
        } catch {
            guard let network = error as? NWError, case .tls(let status) = network else {
                return XCTFail("expected actual TLS certificate failure, got \(error)")
            }
            XCTAssertTrue([errSSLBadCert, errSSLXCertChainInvalid, errSSLUnknownRootCert, errSSLNoRootCert].contains(status),
                "expected certificate rejection, got TLS status \(status)")
        }
    }
    func testMalformedProtobufFails() throws {
        for payload: [UInt8] in [[10, 3, 65], [10, 1, 255], [8] + Array(repeating: 255, count: 10)] {
            let n = UInt32(payload.count)
            let data = Data([0, UInt8(n >> 24), UInt8(n >> 16 & 255), UInt8(n >> 8 & 255), UInt8(n & 255)] + payload)
            let response = LabGRPCResponse(headers: [:], trailers: ["grpc-status": ["0"]], status: 0, statusMessage: "", body: data)
            XCTAssertThrowsError(try response.echoMessage())
        }
    }
}
