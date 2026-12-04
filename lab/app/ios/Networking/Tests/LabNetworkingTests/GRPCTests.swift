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
