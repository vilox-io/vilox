import Foundation
import Network
import Darwin

// Only the SDK boundary is controlled. NativeServer, ExecutionSession, schema
// validation and Foundation/Network serialization are production code.
private enum Harness {
    static let lock = NSLock()
    static let outputLock = NSLock()
    static var mainGate: DispatchSemaphore?
    static var readGate: DispatchSemaphore?
    static var inputGate: DispatchSemaphore?
    static var slowNextRead = false
    static var uncertainNextInput = false
    static var reads = 0
    static var inputs = 0
    static var closed = 0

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
        case "hold-input":
            lock.lock(); inputGate = DispatchSemaphore(value: 0); lock.unlock()
            emit("command", ["id": id])
        case "release-input":
            lock.lock(); let gate = inputGate; inputGate = nil; lock.unlock()
            gate?.signal()
            emit("command", ["id": id])
        case "uncertain-next-input":
            lock.lock(); uncertainNextInput = true; lock.unlock()
            emit("command", ["id": id])
        case "barrier":
            DispatchQueue.main.async { emit("barrier", ["id": id]) }
        case "counts":
            lock.lock(); let r = reads; let i = inputs; let c = closed; lock.unlock()
            emit("counts", ["id": id, "reads": r, "inputs": i, "closed": c])
        default: fatalError("unexpected test control")
        }
    }
}

final class NativeExecutor {
    private let session: ExecutionSession
    init(session: ExecutionSession, config: [String: Any]) throws { self.session = session }
    func capabilities() -> [String: Any] { [:] }
    func observe(projection: String) throws -> [String: Any] {
        Harness.read("observe")
        return ["tree": [], "captureSeq": "1", "sessionId": session.id]
    }
    func candidate(fields: [String]) throws -> [String: Any] {
        Harness.read("candidate")
        return ["tree": [], "captureSeq": "1", "sessionId": session.id,
                "appContext": "dev.vilox.demo", "viewport": [:],
                "treeStructure": "hierarchical", "treeComplete": false]
    }
    func appContext() throws -> [String: Any] {
        Harness.read("app-context")
        return ["deviceId": "device", "sessionId": session.id, "appContext": "dev.vilox.demo"]
    }
    func close() {
        precondition(session.status().state == "stopped")
        Harness.lock.lock(); Harness.closed += 1; Harness.lock.unlock()
    }
    func execute(_ command: [String: Any], task: ExecutionSession.Task,
                 completion: @escaping (NativeExecutionReply) -> Void) {
        do { try session.checkActive(task) }
        catch {
            completion(session.finish(task, status: "rejected", code: "NATIVE_SESSION_STOPPING")!)
            return
        }
        Harness.lock.lock()
        Harness.inputs += 1
        let gate = Harness.inputGate
        let uncertain = Harness.uncertainNextInput
        Harness.uncertainNextInput = false
        Harness.lock.unlock()
        Harness.emit("input-start", ["requestId": command["requestId"]!])
        DispatchQueue.global().async {
            gate?.wait()
            DispatchQueue.main.async {
                let result = self.session.finish(task, status: uncertain ? "interrupted" : "completed",
                    code: uncertain ? "NATIVE_EVENT_COMPLETION_UNCONFIRMED" : nil)!
                Harness.emit("input-settled", ["requestId": command["requestId"]!])
                completion(result)
            }
        }
    }
}

@main
struct NativeReadLifetimeChecks {
    static func main() throws {
        let port = Int(CommandLine.arguments[1])!
        let server = try NativeServer(config: ["deviceId": "device", "preparationId": "test-preparation",
            "allowedApps": ["dev.vilox.demo"], "listenHost": "127.0.0.1", "port": port],
            schema: URL(fileURLWithPath: CommandLine.arguments[2]))
        server.start()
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
