import Foundation
import Network
import Darwin

// XCTest is deliberately absent: the real NativeServer is compiled unchanged
// with controlled executor/journal boundaries and real local TCP connections.
private enum Harness {
    static let lock = NSLock()
    static let outputLock = NSLock()
    static var mainGate: DispatchSemaphore?
    static var readGate: DispatchSemaphore?
    static var slowNextRead = false
    static var reads = 0
    static var inputs = 0

    static func emit(_ event: String, _ fields: [String: Any] = [:]) {
        var object = fields
        object["event"] = event
        let bytes = try! JSONSerialization.data(withJSONObject: object, options: [.sortedKeys])
        outputLock.lock()
        FileHandle.standardOutput.write(bytes + Data([10]))
        outputLock.unlock()
    }

    static func read(_ method: String) {
        lock.lock()
        reads += 1
        let count = reads
        let gate = slowNextRead ? readGate : nil
        slowNextRead = false
        lock.unlock()
        emit("read-start", ["method": method, "count": count])
        gate?.wait()
        emit("read-end", ["method": method, "count": count])
    }

    static func command(_ value: [String: Any]) {
        let id = value["id"] as! Int
        switch value["command"] as! String {
        case "hold-main":
            let gate = DispatchSemaphore(value: 0)
            lock.lock(); mainGate = gate; lock.unlock()
            DispatchQueue.main.async {
                emit("main-held", ["id": id])
                gate.wait()
                emit("main-released", ["id": id])
            }
        case "release-main":
            lock.lock(); let gate = mainGate; mainGate = nil; lock.unlock()
            gate?.signal()
            emit("command", ["id": id])
        case "slow-next-read":
            lock.lock()
            readGate = DispatchSemaphore(value: 0)
            slowNextRead = true
            lock.unlock()
            emit("command", ["id": id])
        case "release-read":
            lock.lock(); let gate = readGate; readGate = nil; lock.unlock()
            gate?.signal()
            emit("command", ["id": id])
        case "barrier":
            DispatchQueue.main.async { emit("barrier", ["id": id]) }
        case "counts":
            lock.lock(); let r = reads; let i = inputs; lock.unlock()
            emit("counts", ["id": id, "reads": r, "inputs": i])
        default: fatalError("unexpected test control")
        }
    }
}

enum ViloxError: Error { case invalid(String) }
func required(_ value: [String: Any], _ key: String) throws -> String {
    guard let string = value[key] as? String else { throw ViloxError.invalid(key) }
    return string
}
func jsonObject(_ data: Data) throws -> [String: Any] {
    guard let object = try JSONSerialization.jsonObject(with: data) as? [String: Any] else {
        throw ViloxError.invalid("object")
    }
    return object
}
func jsonBytes(_ value: [String: Any]) throws -> Data {
    try JSONSerialization.data(withJSONObject: value, options: [.sortedKeys])
}
enum NativeIdentity { static let schemaHash = "schema"; static let sourceHash = "source" }
enum RuntimeIdentity {
    static let kind = "simulator"
    static let architectures = ["arm64"]
    static func platformIdentity() throws -> String { "test-boundary" }
}
final class SchemaValidator {
    init(url: URL) throws {}
    func validate(_ name: String, _ value: Any) throws {}
}
final class NativeJournal {
    let deviceId = "device"
    let providerInstance = "provider"
    let journalInstance = "journal"
    var controller: String {
        Harness.emit("controller-checked")
        return "controller"
    }
    init(config: [String: Any], group: String?) throws {}
    func epoch() throws -> String { "epoch" }
    func fence(_ epoch: String) throws -> [String: Any] { ["epoch": epoch] }
    func proof() throws -> [String: Any] { [:] }
    func provesNotAdmitted(_ params: [String: Any], validate: (String, Any) throws -> Void) throws -> Bool { false }
    func admit(_ params: [String: Any], wire: String) throws -> ([String: Any], Bool) {
        Harness.emit("input-admitted")
        return (["inputId": "input", "state": "admitted"], true)
    }
    func settle() {
        Harness.lock.lock(); Harness.inputs += 1; Harness.lock.unlock()
        Harness.emit("input-settled")
    }
}
final class NativeExecutor {
    private let journal: NativeJournal
    init(journal: NativeJournal, config: [String: Any]) throws { self.journal = journal }
    func capabilities() -> [String: Any] { [:] }
    func observe() throws -> [String: Any] {
        Harness.read("observe")
        return ["tree": [], "captureSeq": "1"]
    }
    func candidate() throws -> [String: Any] {
        Harness.read("candidate")
        return ["tree": [], "captureSeq": "1"]
    }
    func appContext(expectedEpoch: String) throws -> [String: Any] {
        Harness.read("app-context")
        return ["epoch": expectedEpoch, "appId": "dev.vilox.demo"]
    }
    func execute(_ params: [String: Any], admitted: [String: Any], completion: @escaping ([String: Any]) -> Void) {
        Harness.emit("input-start")
        journal.settle()
        completion(["inputId": "input", "state": "settled_ok"])
    }
}

@main
struct NativeReadLifetimeChecks {
    static func main() throws {
        let port = Int(CommandLine.arguments[1])!
        let server = try NativeServer(config: ["listenHost": "127.0.0.1", "port": port], group: nil,
                                      schema: URL(fileURLWithPath: "/unused-test-schema"))
        server.start()
        // Readiness comes from a real connection callback rather than a sleep.
        let probe = NWConnection(host: "127.0.0.1", port: NWEndpoint.Port(rawValue: UInt16(port))!, using: .tcp)
        probe.stateUpdateHandler = { state in
            switch state {
            case .ready: Harness.emit("ready"); probe.cancel()
            case .failed: Harness.emit("probe-failed"); exit(1)
            default: break
            }
        }
        probe.start(queue: DispatchQueue(label: "read-lifetime-probe"))
        DispatchQueue.global().async {
            while let line = readLine() {
                do { Harness.command(try jsonObject(Data(line.utf8))) }
                catch { Harness.emit("bad-control"); exit(1) }
            }
            server.stop()
            exit(0)
        }
        dispatchMain()
    }
}
