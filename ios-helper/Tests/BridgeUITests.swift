import XCTest
import Network
import UIKit

// MTest's own simulator bridge. Each simulator has a distinct runner container,
// so parallel runs cannot exchange commands or UI snapshots.
final class BridgeUITests: XCTestCase {
    private var treeTruncated = false
    private let protocolVersion = 1
    private let fileManager = FileManager.default

    func testBridge() throws {
        let folder = try XCTUnwrap(fileManager.urls(for: .documentDirectory, in: .userDomainMask).first).appendingPathComponent("mtest-bridge", isDirectory: true)
        try fileManager.createDirectory(at: folder, withIntermediateDirectories: true)
        let ready = folder.appendingPathComponent("ready.json")
        let secret = UUID().uuidString + UUID().uuidString
        let queue = DispatchQueue(label: "mtest-rpc")
        let condition = NSCondition()
        var requests: [([String: Any], NWConnection)] = []
        let parameters = NWParameters.tcp
        parameters.requiredLocalEndpoint = .hostPort(host: .ipv4(.loopback), port: .any)
        let listener = try NWListener(using: parameters)
        let started = DispatchSemaphore(value: 0)
        listener.stateUpdateHandler = { state in
            switch state { case .ready, .failed: started.signal(); default: break }
        }
        listener.newConnectionHandler = { connection in
            connection.start(queue: queue)
            var buffer = Data()
            func receive() {
                connection.receive(minimumIncompleteLength: 1, maximumLength: 65536) { data, _, complete, error in
                    if let data { buffer.append(data) }
                    if buffer.count > 1024 * 1024 { connection.cancel(); return }
                    while let newline = buffer.firstIndex(of: 10) {
                        let message = buffer.prefix(upTo: newline)
                        buffer.removeSubrange(...newline)
                        guard let request = (try? JSONSerialization.jsonObject(with: message)) as? [String: Any],
                              request["token"] as? String == secret, request["id"] is String else { connection.cancel(); return }
                        condition.lock()
                        if requests.count < 8 { requests.append((request, connection)); condition.signal() }
                        else { connection.cancel() }
                        condition.unlock()
                    }
                    if complete || error != nil { connection.cancel() } else { receive() }
                }
            }
            receive()
        }
        listener.start(queue: queue)
        guard started.wait(timeout: .now() + 10) == .success, let port = listener.port else { throw NSError(domain: "MTest", code: 1) }
        try write(["protocol": protocolVersion, "pid": Int(ProcessInfo.processInfo.processIdentifier), "port": Int(port.rawValue), "token": secret], to: ready)
        defer { listener.cancel(); try? fileManager.removeItem(at: ready) }
        var running = true
        while running {
            condition.lock()
            while requests.isEmpty { condition.wait() }
            let (request, connection) = requests.removeFirst()
            condition.unlock()
            var response: [String: Any]
            if let deadline = request["deadline"] as? Double, deadline > Date().timeIntervalSince1970 * 1000 {
                response = handle(request)
            } else { response = ["ok": false, "error": "DEADLINE_EXPIRED"] }
            response["id"] = request["id"]
            var data = try JSONSerialization.data(withJSONObject: response)
            data.append(10)
            let sent = DispatchSemaphore(value: 0)
            connection.send(content: data, completion: .contentProcessed { _ in sent.signal() })
            _ = sent.wait(timeout: .now() + 3)
            if request["command"] as? String == "shutdown" { running = false }
        }
    }

    private func write(_ value: [String: Any], to url: URL) throws {
        let data = try JSONSerialization.data(withJSONObject: value, options: [.fragmentsAllowed])
        try data.write(to: url, options: .atomic)
    }

    private func handle(_ request: [String: Any]) -> [String: Any] {
        guard request["protocol"] as? Int == protocolVersion,
              let command = request["command"] as? String else { return ["ok": false, "error": "INVALID_REQUEST"] }
        if command == "shutdown" { return ["ok": true] }
        guard let bundleId = request["bundleId"] as? String,
              bundleId.range(of: "^[A-Za-z0-9.-]+$", options: .regularExpression) != nil else {
            return ["ok": false, "error": "INVALID_BUNDLE_ID"]
        }
        var activeBundle = bundleId
        var app = XCUIApplication(bundleIdentifier: bundleId)
        if command == "snapshot" {
            let system = XCUIApplication(bundleIdentifier: "com.apple.springboard")
            if system.alerts.count > 0 {app = system;activeBundle = "com.apple.springboard"}
        }
        do {
            switch command {
            case "launch":
                if request["coldStart"] as? Bool == true { app.terminate() }
                app.activate()
                return ["ok": true, "bundleId": bundleId]
            case "snapshot":
                guard app.state == .runningForeground else { return ["ok": false, "error": "APP_NOT_FOREGROUND"] }
                let frame = app.frame
                guard frame.width > 0 && frame.height > 0 else { return ["ok": false, "error": "INVALID_SCREEN"] }
                var result: [String: Any] = ["ok": true, "bundleId": activeBundle, "width": frame.width, "height": frame.height]
                if request["tree"] as? Bool != false {
                    treeTruncated = false
                    var count = 0
                    let windows = app.windows.allElementsBoundByIndex
                    guard !windows.isEmpty && windows.count <= 20 else { return ["ok": false, "error": "WINDOW_SCOPE_UNAVAILABLE"] }
                    var children: [[String: Any]] = []
                    for window in windows {
                        children.append(tree(try window.snapshot(), depth: 1, count: &count))
                    }
                    result["tree"] = ["type": "Application", "identifier": bundleId, "enabled": true,
                                      "frame": ["x": frame.minX, "y": frame.minY, "width": frame.width, "height": frame.height], "children": children]
                    result["treeComplete"] = !treeTruncated
                }
                if request["screenshot"] as? Bool == true {
                    result["screenshot"] = XCUIScreen.main.screenshot().pngRepresentation.base64EncodedString()
                }
                return result
            case "tap", "long_press", "double_tap":
                guard app.state == .runningForeground, let x = request["x"] as? Double,
                      let y = request["y"] as? Double else { return ["ok": false, "error": "APP_NOT_FOREGROUND"] }
                let frame = app.frame
                guard x >= 0 && y >= 0 && x < frame.width && y < frame.height else { return ["ok": false, "error": "INVALID_COORDINATE"] }
                let coordinate = app.coordinate(withNormalizedOffset: CGVector(dx: x / frame.width, dy: y / frame.height))
                if command == "long_press" { coordinate.press(forDuration: max(0.3, min(request["duration"] as? Double ?? 0.7, 3))) }
                else if command == "double_tap" { coordinate.doubleTap() }
                else { coordinate.tap() }
                return ["ok": true]
            case "swipe":
                guard app.state == .runningForeground,
                      let x1 = request["x1"] as? Double, let y1 = request["y1"] as? Double,
                      let x2 = request["x2"] as? Double, let y2 = request["y2"] as? Double,
                      let duration = request["duration"] as? Double else { return ["ok": false, "error": "INVALID_SWIPE"] }
                let frame = app.frame
                guard frame.width > 0 && frame.height > 0,
                      [x1, x2].allSatisfy({ $0 >= 0 && $0 < frame.width }),
                      [y1, y2].allSatisfy({ $0 >= 0 && $0 < frame.height }) else { return ["ok": false, "error": "INVALID_COORDINATE"] }
                let from = app.coordinate(withNormalizedOffset: CGVector(dx: x1 / frame.width, dy: y1 / frame.height))
                let to = app.coordinate(withNormalizedOffset: CGVector(dx: x2 / frame.width, dy: y2 / frame.height))
                from.press(forDuration: max(0.05, min(duration, 3)), thenDragTo: to)
                return ["ok": true]
            case "clear", "fill_text":
                guard app.state == .runningForeground, let value = request["text"] as? String, value.count <= 4000,
                      let bounds = request["bounds"] as? [Double], bounds.count == 4 else { return ["ok": false, "error": "INVALID_FILL"] }
                let identifier = request["identifier"] as? String ?? ""
                let candidates = app.descendants(matching: .any).matching(identifier: identifier).allElementsBoundByIndex.filter {
                    ($0.elementType == .textField || $0.elementType == .textView || $0.elementType == .searchField) &&
                    $0.identifier == identifier
                }
                guard candidates.count == 1 else { return ["ok": false, "error": "AMBIGUOUS_FILL_TARGET"] }
                let field = candidates[0]
                guard field.isEnabled && field.isHittable else { return ["ok": false, "error": "FILL_TARGET_NOT_ACTIONABLE"] }
                let live = field.frame
                if command == "clear" && (abs(live.minX-bounds[0]) >= 4 || abs(live.minY-bounds[1]) >= 4 || abs(live.maxX-bounds[2]) >= 4 || abs(live.maxY-bounds[3]) >= 4) {
                    return ["ok": false, "error": "FILL_TARGET_MOVED", "expectedBounds": bounds, "actualBounds": [live.minX,live.minY,live.maxX,live.maxY]]
                }
                if command == "clear" {
                    field.tap()
                    field.typeKey("a", modifierFlags: .command)
                    let pasteboard = UIPasteboard.general
                    let previous = pasteboard.items
                    field.typeKey("x", modifierFlags: .command)
                    let generation = pasteboard.changeCount
                    if pasteboard.changeCount == generation { pasteboard.items = previous }
                } else if !value.isEmpty {
                    do {
                        let pasteboard = UIPasteboard.general
                        let previous = pasteboard.items
                        pasteboard.string = value
                        let generation = pasteboard.changeCount
                        defer { if pasteboard.changeCount == generation { pasteboard.items = previous } }
                        field.typeKey("v", modifierFlags: .command)
                    }
                }
                return ["ok": true]
            case "type":
                guard app.state == .runningForeground, let value = request["text"] as? String,
                      value.count <= 4000 else { return ["ok": false, "error": "INVALID_TEXT"] }
                app.typeText(value)
                return ["ok": true]
            default:
                return ["ok": false, "error": "UNSUPPORTED_COMMAND"]
            }
        } catch {
            return ["ok": false, "error": String(describing: error)]
        }
    }

    private func typeName(_ type: XCUIElement.ElementType) -> String {
        switch type {
        case .application: return "Application"
        case .keyboard: return "Keyboard"
        case .key: return "Key"
        case .textView: return "TextView"
        case .button: return "Button"
        case .staticText: return "StaticText"
        case .textField: return "TextField"
        case .secureTextField: return "SecureTextField"
        case .searchField: return "SearchField"
        case .image: return "Image"
        case .cell: return "Cell"
        case .scrollView: return "ScrollView"
        case .table: return "Table"
        case .collectionView: return "CollectionView"
        case .navigationBar: return "NavigationBar"
        case .tabBar: return "TabBar"
        case .link: return "Link"
        case .switch: return "Switch"
        case .webView: return "WebView"
        default: return "Type\(type.rawValue)"
        }
    }

    private func tree(_ node: any XCUIElementSnapshot, depth: Int, count: inout Int) -> [String: Any] {
        count += 1
        let frame = node.frame
        var children: [[String: Any]] = []
        if depth < 60 && count < 12000 {
            for child in node.children {
                if count >= 12000 { break }
                children.append(tree(child, depth: depth + 1, count: &count))
            }
        }
        if (depth >= 60 || count >= 12000) && !node.children.isEmpty { treeTruncated = true }
        return ["placeholder": node.placeholderValue ?? "", "selected": node.isSelected, "type": typeName(node.elementType), "label": node.label, "identifier": node.identifier,
                "value": node.elementType == .secureTextField ? "" : (node.value.map { String(describing: $0) } ?? ""), "enabled": node.isEnabled,
                "frame": ["x": frame.minX, "y": frame.minY, "width": frame.width, "height": frame.height],
                "children": children]
    }
}
