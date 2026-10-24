import Foundation
import Network
import CryptoKit

final class NativeServer {
    private struct Request {
        let path: String
        let bytes: Data
        let params: [String: Any]
        let connectionBoundRead: Bool
    }

    // Only reads follow the response connection's lifetime. Admitted inputs
    // must execute and settle even when their response connection disappears.
    private final class ReadRequest {
        private enum Phase { case queued, reading, responding, closed }
        private let connection: NWConnection
        private let connectionBound: Bool
        private let lock = NSLock()
        private var phase = Phase.queued

        init(_ connection: NWConnection, requestStreamComplete: Bool, connectionBound: Bool) {
            self.connection = connection
            self.connectionBound = connectionBound
            connection.stateUpdateHandler = { [weak self] state in
                switch state {
                case .failed, .cancelled: self?.cancel()
                default: break
                }
            }
            if requestStreamComplete { peerWriteClosed() }
            else { monitor() }
        }

        private func monitor() {
            connection.receive(minimumIncompleteLength: 1, maximumLength: 1) { [self] data, _, complete, error in
                if error != nil || !(data?.isEmpty ?? true) {
                    // This connection accepts exactly one framed HTTP request.
                    cancel()
                } else if !complete {
                    monitor()
                } else {
                    peerWriteClosed()
                }
            }
        }

        private func peerWriteClosed() {
            // FIN alone is legal HTTP half-close. Only an explicit connection
            // lifetime declaration makes it abandonment of this read request.
            if connectionBound { cancel() }
            else { NSLog("Vilox native diagnostic: NATIVE_READ_PEER_WRITE_CLOSED") }
        }

        func beginRead() -> Bool {
            lock.lock()
            defer { lock.unlock() }
            guard phase == .queued else { return false }
            phase = .reading
            return true
        }

        func beginResponse() -> Bool {
            lock.lock()
            defer { lock.unlock() }
            guard phase == .reading else { return false }
            phase = .responding
            return true
        }

        func finish() {
            lock.lock()
            phase = .closed
            lock.unlock()
            connection.cancel()
        }

        private func cancel() {
            lock.lock()
            let previous = phase
            phase = .closed
            lock.unlock()
            guard previous != .closed else { return }
            switch previous {
            case .queued: NSLog("Vilox native diagnostic: NATIVE_READ_CANCELLED_QUEUED")
            case .reading: NSLog("Vilox native diagnostic: NATIVE_READ_CANCELLED_ACTIVE")
            default: break
            }
            connection.cancel()
        }
    }

    private let journal: NativeJournal
    private let executor: NativeExecutor
    private let validator: SchemaValidator
    private let listener: NWListener
    private let controls = DispatchQueue(label: "dev.vilox.mobile.control", attributes: .concurrent)
    private let native = DispatchQueue(label: "dev.vilox.mobile.native")

    convenience init(config: [String: Any], group: String?, schema: URL) throws {
        try self.init(config: config, journal: NativeJournal(config: config, group: group), schema: schema)
    }

    init(config: [String: Any], journal: NativeJournal, schema: URL) throws {
        self.journal = journal
        executor = try NativeExecutor(journal: journal, config: config)
        validator = try SchemaValidator(url: schema)
        let params = NWParameters(tls: nil, tcp: NWProtocolTCP.Options())
        let host = NWEndpoint.Host(try required(config, "listenHost"))
        guard let rawPort = config["port"] as? Int, rawPort > 0, rawPort <= 65535,
              let port = NWEndpoint.Port(rawValue: UInt16(rawPort)) else { throw ViloxError.invalid("port") }
        params.requiredLocalEndpoint = .hostPort(host: host, port: port)
        listener = try NWListener(using: params)
        listener.newConnectionHandler = { [weak self] in self?.accept($0) }
    }

    func start() { listener.start(queue: controls) }
    func stop() { listener.cancel() }

    private func accept(_ connection: NWConnection) {
        connection.start(queue: controls)
        read(connection, buffer: Data())
    }

    private func read(_ connection: NWConnection, buffer: Data) {
        connection.receive(minimumIncompleteLength: 1, maximumLength: 65536) { [weak self] data, _, complete, error in
            guard let self = self, error == nil else { connection.cancel(); return }
            var accumulated = buffer
            if let data = data { accumulated.append(data) }
            do {
                if let request = try self.parse(accumulated, complete: complete) {
                    try self.route(connection, request: request, requestStreamComplete: complete)
                } else { self.read(connection, buffer: accumulated) }
            } catch { connection.cancel() }
        }
    }

    private func parse(_ accumulated: Data, complete: Bool) throws -> Request? {
        guard accumulated.count <= 4 * 1024 * 1024 else { throw ViloxError.invalid("request budget") }
        guard let end = accumulated.range(of: Data("\r\n\r\n".utf8)) else {
            if complete { throw ViloxError.invalid("incomplete request") }
            return nil
        }
        guard end.lowerBound < 16384,
              let head = String(data: accumulated[..<end.lowerBound], encoding: .utf8) else {
            throw ViloxError.invalid("request header")
        }
        let lines = head.components(separatedBy: "\r\n")
        let first = lines[0].split(separator: " ")
        guard first.count == 3, first[0] == "POST",
              !lines.contains(where: { $0.lowercased().hasPrefix("transfer-encoding:") }),
              let sizeLine = lines.first(where: { $0.lowercased().hasPrefix("content-length:") }),
              let size = Int(sizeLine.split(separator: ":", maxSplits: 1, omittingEmptySubsequences: false)[1]
                .trimmingCharacters(in: .whitespaces)), size >= 2, size <= 4 * 1024 * 1024 else {
            throw ViloxError.invalid("request framing")
        }
        let body = accumulated[end.upperBound...]
        if body.count < size {
            if complete { throw ViloxError.invalid("incomplete body") }
            return nil
        }
        guard body.count == size else { throw ViloxError.invalid("body length") }
        let path = String(first[1])
        var connectionBoundRead = false
        if path == "/v1/observe" || path == "/v1/candidate" || path == "/v1/app-context" {
            let declarations = lines.dropFirst().filter { $0.lowercased().hasPrefix("x-vilox-read-lifetime:") }
            guard declarations.count <= 1 else { throw ViloxError.invalid("read lifetime") }
            if let declaration = declarations.first {
                let value = declaration.dropFirst("X-Vilox-Read-Lifetime:".count)
                    .trimmingCharacters(in: .whitespaces)
                guard value == "connection" else { throw ViloxError.invalid("read lifetime") }
                connectionBoundRead = true
            }
        }
        let bytes = Data(body)
        return Request(path: path, bytes: bytes, params: try jsonObject(bytes),
            connectionBoundRead: connectionBoundRead)
    }

    private func route(_ connection: NWConnection, request: Request, requestStreamComplete: Bool) throws {
        let params = request.params
        switch request.path {
        case "/v1/input": try input(connection, request: request)
        case "/v1/hello":
            guard try required(params, "deviceId") == journal.deviceId else { throw ViloxError.invalid("identity") }
            respond(connection, value: ["protocolVersion": "1.0.0", "schemaHash": NativeIdentity.schemaHash,
                "sourceHash": NativeIdentity.sourceHash, "device": ["deviceId": journal.deviceId,
                "platformIdentityRef": try RuntimeIdentity.platformIdentity(), "platform": "ios",
                "kind": RuntimeIdentity.kind, "architectures": RuntimeIdentity.architectures,
                "model": "iOS XCTest device", "osVersion": ProcessInfo.processInfo.operatingSystemVersionString,
                "epoch": try journal.epoch(), "fenced": false, "providerInstance": journal.providerInstance,
                "journalInstanceId": journal.journalInstance, "controllerBinding": journal.controller,
                "readiness": [:], "capabilities": executor.capabilities()]])
        case "/v1/fence":
            try requireController(params)
            respond(connection, value: try journal.fence(required(params, "epoch")))
        case "/v1/journal":
            try requireController(params)
            respond(connection, value: try journal.proof())
        case "/v1/observe", "/v1/candidate":
            try requireController(params)
            observe(connection, requestStreamComplete: requestStreamComplete,
                connectionBound: request.connectionBoundRead, candidate: request.path == "/v1/candidate")
        case "/v1/app-context":
            try validator.validate("NativeAppContextParams", params)
            try requireController(params)
            let epoch = try required(params, "epoch")
            let read = ReadRequest(connection, requestStreamComplete: requestStreamComplete,
                connectionBound: request.connectionBoundRead)
            DispatchQueue.main.async {
                guard read.beginRead() else { return }
                do {
                    let context = try self.executor.appContext(expectedEpoch: epoch)
                    try self.validator.validate("NativeAppContext", context)
                    guard read.beginResponse() else { return }
                    self.respond(connection, value: context, completion: read.finish)
                } catch {
                    guard read.beginResponse() else { return }
                    self.respond(connection, value: ["code": "NATIVE_APP_CONTEXT_UNAVAILABLE"], status: 503,
                        completion: read.finish)
                }
            }
        default: connection.cancel()
        }
    }

    private func requireController(_ params: [String: Any]) throws {
        guard try required(params, "controllerBinding") == journal.controller else { throw ViloxError.invalid("binding") }
    }

    private func input(_ connection: NWConnection, request: Request) throws {
        do {
            try validator.validate("NativeCommand", request.params)
            try validator.validate("input:" + required(request.params, "operation"), request.params["params"] ?? NSNull())
        } catch {
            // This catch ends before admission. Neither admission failures nor
            // asynchronous XCTest failures may claim that input never entered.
            let refusal = inputRejection(request.params)
            respond(connection, value: refusal ?? ["code": "NATIVE_REQUEST_INVALID", "method": "input"], status: 400)
            return
        }
        let wire = SHA256.hash(data: request.bytes).map { String(format: "%02x", $0) }.joined()
        let (receipt, execute) = try journal.admit(request.params, wire: wire)
        if !execute { respond(connection, value: receipt); return }
        native.async {
            DispatchQueue.main.async {
                self.executor.execute(request.params, admitted: receipt) { result in
                    self.respond(connection, value: result)
                }
            }
        }
    }

    private func inputRejection(_ command: [String: Any]) -> [String: Any]? {
        guard command["protocolVersion"] as? String == "1.0.0",
              let id = command["inputId"] as? String, !id.isEmpty, id.unicodeScalars.count <= 200,
              let hash = command["payloadHash"] as? String, hash.utf8.count == 64,
              hash.utf8.allSatisfy({ (48...57).contains($0) || (97...102).contains($0) }),
              let operation = command["operation"] as? String, !operation.isEmpty else { return nil }
        do {
            guard try journal.provesNotAdmitted(command, validate: validator.validate) else { return nil }
            let refusal: [String: Any] = ["code": "NATIVE_INPUT_NOT_ADMITTED", "method": "input",
                "inputId": id, "payloadHash": hash, "operation": operation,
                "controllerBinding": journal.controller, "epoch": try required(command, "epoch"),
                "providerInstance": journal.providerInstance, "journalInstanceId": journal.journalInstance]
            try validator.validate("NativeInputRejection", refusal)
            return refusal
        } catch { return nil }
    }

    private func observe(_ connection: NWConnection, requestStreamComplete: Bool, connectionBound: Bool, candidate: Bool) {
        let read = ReadRequest(connection, requestStreamComplete: requestStreamComplete,
            connectionBound: connectionBound)
        DispatchQueue.main.async {
            guard read.beginRead() else { return }
            let response = NativeObservationResponse.capture(method: candidate ? .candidate : .observe) {
                if candidate {
                    let value = try self.executor.candidate()
                    try self.validator.validate("NativeCandidate", value)
                    return value
                }
                return try self.executor.observe()
            }
            guard read.beginResponse() else { return }
            connection.send(content: response.httpBytes, completion: .contentProcessed { error in
                // Once a send starts it cannot be replaced by a second response.
                // The host must treat any incomplete response as a transport failure.
                if error != nil { NSLog("Vilox native diagnostic: NATIVE_OBSERVATION_TRANSPORT_FAILED") }
                read.finish()
            })
        }
    }

    private func respond(_ connection: NWConnection, value: [String: Any], status: Int = 200,
                         completion: (() -> Void)? = nil) {
        let finish = completion ?? { connection.cancel() }
        guard let body = try? jsonBytes(value) else { finish(); return }
        let reason = status == 200 ? "OK" : status == 400 ? "Bad Request" : "Service Unavailable"
        var out = Data("HTTP/1.1 \(status) \(reason)\r\nContent-Type: application/json\r\nContent-Length: \(body.count)\r\nConnection: close\r\n\r\n".utf8)
        out.append(body)
        connection.send(content: out, completion: .contentProcessed { _ in finish() })
    }
}
