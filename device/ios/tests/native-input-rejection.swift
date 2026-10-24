import Foundation
import Network
import Darwin

// Compile the production server, schema validator and SQLite journal unchanged.
// XCTest alone is controlled: its failure leaves the real admitted row in flight.
enum RuntimeIdentity {
    static let kind = "simulator"
    static let architectures = ["arm64"]
    static func platformIdentity() throws -> String { "isolated-http-check" }
}
final class NativeExecutor {
    init(journal: NativeJournal, config: [String: Any]) throws {}
    func capabilities() -> [String: Any] { [:] }
    func observe() throws -> [String: Any] { throw ViloxError.invalid("not a capture test") }
    func candidate() throws -> [String: Any] { throw ViloxError.invalid("not a candidate capture test") }
    func appContext(expectedEpoch: String) throws -> [String: Any] { throw ViloxError.invalid("not a context test") }
    func execute(_ params: [String: Any], admitted: [String: Any], completion: @escaping ([String: Any]) -> Void) {
        var unresolved = admitted
        unresolved["outcome"] = "unknown"
        completion(unresolved)
    }
}

@main
struct NativeInputRejectionChecks {
    static func main() throws {
        let port = Int(CommandLine.arguments[1])!
        let directory = URL(fileURLWithPath: CommandLine.arguments[2], isDirectory: true)
        let config: [String: Any] = ["listenHost": "127.0.0.1", "port": port,
            "controllerBinding": "controller-test", "deviceId": "device-test"]
        let journal = try NativeJournal(config: config, fenceFile: FenceFile(directory: directory))
        let server = try NativeServer(config: config, journal: journal,
            schema: URL(fileURLWithPath: CommandLine.arguments[3]))
        server.start()
        DispatchQueue.global().async {
            while let line = readLine() {
                do {
                    let request = try jsonObject(Data(line.utf8))
                    guard request["method"] as? String == "seed", let command = request["command"] as? [String: Any] else {
                        throw ViloxError.invalid("test control")
                    }
                    let (receipt, admitted) = try journal.admit(command, wire: "test-seed")
                    let response = try jsonBytes(["receipt": receipt, "admitted": admitted])
                    FileHandle.standardOutput.write(response + Data([10]))
                } catch {
                    FileHandle.standardOutput.write(Data("{\"error\":\"test-control-failed\"}\n".utf8))
                }
            }
            server.stop()
            exit(0)
        }
        dispatchMain()
    }
}
