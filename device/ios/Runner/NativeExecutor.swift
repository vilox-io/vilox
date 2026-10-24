import XCTest
import UIKit
import ImageIO
import os

// Physical pixel regions use exclusive right/bottom edges, without tolerance.
private enum NativeVisualGuard {
    enum Failure: Error { case invalid, changed }
    static func bounds(_ value: Any, width: Int, height: Int, x: Double, y: Double) throws -> [Int] {
        guard let object = value as? [String: Any], object.count == 1,
              let numbers = object["bounds"] as? [NSNumber], numbers.count == 4,
              numbers.allSatisfy({ CFGetTypeID($0) != CFBooleanGetTypeID() && $0.doubleValue.isFinite && $0.doubleValue >= 0 && $0.doubleValue <= Double(Int32.max) && $0.doubleValue.rounded() == $0.doubleValue }) else { throw Failure.invalid }
        let edges = numbers.map { $0.intValue }
        guard edges[0] < edges[2], edges[1] < edges[3], edges[2] <= width, edges[3] <= height,
              x.isFinite, y.isFinite, x >= Double(edges[0]), x < Double(edges[2]), y >= Double(edges[1]), y < Double(edges[3]) else { throw Failure.invalid }
        return edges
    }
    private static func pixels(_ png: Data, width: Int, height: Int, bounds: [Int]) throws -> Data {
        let columns = bounds[2] - bounds[0], rows = bounds[3] - bounds[1]
        // Two region buffers consume at most 32 MiB; source PNGs are bounded
        // separately. Unsupported regions reject before any input is sent.
        guard columns > 0, rows > 0, columns <= 16384, rows <= 16384, columns <= (4 * 1024 * 1024) / rows,
              let source = CGImageSourceCreateWithData(png as CFData, nil),
              let image = CGImageSourceCreateImageAtIndex(source, 0, nil), image.width == width, image.height == height,
              let cropped = image.cropping(to: CGRect(x: bounds[0], y: bounds[1], width: columns, height: rows)) else { throw Failure.invalid }
        var data = Data(count: columns * rows * 4)
        let rendered = data.withUnsafeMutableBytes { storage -> Bool in
            guard let context = CGContext(data: storage.baseAddress, width: columns, height: rows, bitsPerComponent: 8, bytesPerRow: columns * 4,
                                          space: CGColorSpaceCreateDeviceRGB(), bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue | CGBitmapInfo.byteOrder32Big.rawValue) else { return false }
            context.setBlendMode(.copy)
            context.draw(cropped, in: CGRect(x: 0, y: 0, width: columns, height: rows))
            return true
        }
        guard rendered else { throw Failure.invalid }
        return data
    }
    static func unchanged(_ source: Data, _ live: Data, width: Int, height: Int, bounds: [Int]) throws -> Bool {
        return try pixels(source, width: width, height: height, bounds: bounds) == pixels(live, width: width, height: height, bounds: bounds)
    }
}

// Native hit points stay capture-local. A fresh read cannot authorize a new
// location for an older observation, even when the accessibility frame agrees.
private enum NativeHitPointGuard {
    enum Failure: Error { case invalid, changed }
    static func point(source: [Double]?, live: [Double]?, bounds: [Int], viewport: [String: Any]) throws -> CGPoint {
        guard let source, let live, source.count == 2, live.count == 2,
              source.allSatisfy({ $0.isFinite }), live.allSatisfy({ $0.isFinite }) else { throw Failure.invalid }
        guard source == live else { throw Failure.changed }
        guard bounds.count == 4, bounds[0] < bounds[2], bounds[1] < bounds[3],
              let size = viewport["physicalSize"] as? [Int], size.count == 2, size[0] > 0, size[1] > 0,
              let transform = viewport["transform"] as? [Double], transform.count == 6,
              transform.allSatisfy({ $0.isFinite }), transform[0] > 0, transform[3] > 0,
              transform[1] == 0, transform[2] == 0, transform[4] == 0, transform[5] == 0 else { throw Failure.invalid }
        let x = live[0] * transform[0], y = live[1] * transform[3]
        guard x.isFinite, y.isFinite, x >= 0, y >= 0, x < Double(size[0]), y < Double(size[1]),
              x >= Double(bounds[0]), x < Double(bounds[2]), y >= Double(bounds[1]), y < Double(bounds[3]) else { throw Failure.invalid }
        return CGPoint(x: live[0], y: live[1])
    }
}

// Input revalidates the one retained native target, independently of the
// observation's whole-screen bookends. Node IDs never select a new tree index.
private enum NativeTargetGuard {
    enum Failure: Error { case changed }
    static func point(source: [String: Any], live: [String: Any], sourceIdentity: String, liveIdentity: String,
                      sourcePoint: [Double]?, livePoint: [Double]?, viewport: [String: Any]) throws -> CGPoint {
        guard !sourceIdentity.isEmpty, sourceIdentity == liveIdentity,
              live["enabled"] as? Bool == true, live["visible"] as? Bool == true,
              live["clickable"] as? Bool == true else { throw Failure.changed }
        let keys: Set<String> = ["id", "text", "class", "bounds", "inputProtection", "enabled", "clickable", "visible", "checked",
                                 "focused", "label", "placeholder", "role", "selected", "editable"]
        let before = source.filter { keys.contains($0.key) }, after = live.filter { keys.contains($0.key) }
        guard NSDictionary(dictionary: before).isEqual(to: after), let bounds = source["bounds"] as? [Int] else { throw Failure.changed }
        return try NativeHitPointGuard.point(source: sourcePoint, live: livePoint, bounds: bounds, viewport: viewport)
    }
}

/// Every substep belongs to one admission. A fence prevents later substeps.
final class NativeExecutor {
    private static let inputLog = Logger(subsystem: "dev.vilox.mobile.native", category: "input")
    private struct Capture {
        let sequence: String
        let epoch: String
        let app: String
        let orientation: Int
        let viewport: [String: Any]
        let nodes: [[String: Any]]
        let tree: [[String: Any]]
        let treeComplete: Bool
        let targets: [Int: XCUIElement]
        let nativeIdentities: [String]
        let hitPoints: [Int: [Double]]
        let keyboardVisible: Bool?
        let png: Data
    }
    private struct Step {
        let record: Any
        let contact: Bool
        var before: (() throws -> Void)? = nil
        var after: (() throws -> Void)? = nil
    }
    private let journal: NativeJournal
    private let allowed: [String]
    private var current: String
    private var sequence: UInt64 = 0
    private var captures: [Capture] = []
    private var busy = false

    init(journal: NativeJournal, config: [String: Any]) throws {
        self.journal = journal
        allowed = config["allowedApps"] as? [String] ?? []
        guard let first = allowed.first else { throw ViloxError.invalid("explicit allowed Apps required") }
        current = first
    }

    func capabilities() -> [String: Any] {
        // Constructing records probes the private primitives without submitting input.
        func canPrepare(_ operation: String) -> Bool {
            (try? ViloxNativeEvents.record(forOperation: operation, point: .zero, end: CGPoint(x: 1, y: 1),
                                          duration: 0.1, text: "", orientation: 1)) != nil
        }
        let touch = canPrepare("tap"), text = canPrepare("text"), swipe = canPrepare("swipe")
        let selection = canPrepare("replaceSelection") && canPrepare("caretEnd")
        let pinch = (try? ViloxNativeEvents.pinchRecord(atCenter: CGPoint(x: 10, y: 10), radius: 2, scale: 2, duration: 0.1, orientation: 1)) != nil
        let exposed = ["tap": touch, "type": touch && text && selection, "key": text,
                       "swipe": swipe, "gesture": swipe, "drag": canPrepare("drag"), "pinch": pinch,
                       "background": true, "launch": true, "terminate": true]
        var result: [String: Any] = [:]
        for (operation, available) in exposed {
            var capability: [String: Any] = ["operation": operation,
                "status": available ? "available" : "unsupported", "protocolVersion": "1.0.0",
                "certaintyMode": "device_journal", "basis": available
                    ? "XCTest primitives available; each input requires its own durable terminal receipt"
                    : "Required XCTest input primitive unavailable"]
            if operation == "key" && available { capability["supportedKeys"] = ["Enter", "Backspace"] }
            result[operation] = capability
        }
        return result
    }

    private func capture(_ app: String) throws -> (Capture, Data, [[String: Any]]?) {
        let epoch: String
        do { epoch = try journal.epoch() }
        catch { throw NativeObservationFailure.epochUnavailable }
        let value: [AnyHashable: Any]
        do { value = try ViloxNativeEvents.capture(for: XCUIApplication(bundleIdentifier: app)) }
        catch let failure as NSError where failure.domain == ViloxNativeErrorDomain &&
            failure.code == ViloxNativeErrorCode.captureChanged.rawValue {
            throw NativeObservationFailure.captureChanged
        }
        catch { throw NativeObservationFailure.captureFailed }
        guard let geometry = value["geometry"] as? [String: Any],
              let foreground = geometry["foreground"] as? Bool,
              let orientation = geometry["orientation"] as? Int,
              let logicalWidth = geometry["width"] as? Double,
              let logicalHeight = geometry["height"] as? Double,
              let width = value["width"] as? Int, let height = value["height"] as? Int,
              let png = value["png"] as? Data,
              let rawNodes = value["nodes"] as? [[String: Any]],
              let targets = value["targets"] as? [Int: XCUIElement],
              targets.keys.allSatisfy({ rawNodes.indices.contains($0) }),
              let nativeIdentities = value["nativeIdentities"] as? [String], nativeIdentities.count == rawNodes.count,
              let hitPoints = value["hitPoints"] as? [Int: [Double]],
              hitPoints.keys.allSatisfy({ rawNodes.indices.contains($0) }),
              rawNodes.count <= 10000,
              let keyboardVisible = value["keyboardVisible"] as? Bool,
              sequence < UInt64.max else { throw NativeObservationFailure.captureShapeInvalid }
        let rawPeerNodes: [[String: Any]]?
        if foreground {
            guard let peer = value["peerNodes"] as? [[String: Any]], peer.count == rawNodes.count else {
                throw NativeObservationFailure.captureShapeInvalid
            }
            rawPeerNodes = peer
        } else {
            guard rawNodes.isEmpty, value["peerNodes"] == nil else { throw NativeObservationFailure.captureShapeInvalid }
            rawPeerNodes = nil
        }
        guard logicalWidth > 0, logicalHeight > 0, width > 0, height > 0, png.count <= 32 * 1024 * 1024,
              width <= 40_000_000 / height else {
            throw NativeObservationFailure.geometryInvalid
        }
        let afterEpoch: String
        do { afterEpoch = try journal.epoch() }
        catch { throw NativeObservationFailure.epochUnavailable }
        guard epoch == afterEpoch else { throw NativeObservationFailure.epochUnavailable }
        let scaleX = Double(width) / logicalWidth
        let scaleY = Double(height) / logicalHeight
        guard abs(scaleX - scaleY) < 0.01 else { throw NativeObservationFailure.geometryInvalid }
        sequence += 1
        let seq = String(sequence)
        let projected = try NativeCaptureTree.project(rawNodes, sequence: seq, app: app,
                                                      width: width, height: height, scaleX: scaleX, scaleY: scaleY)
        let nodes = projected.nodes, tree = projected.tree
        let peerTree: [[String: Any]]?
        if let rawPeerNodes {
            peerTree = try NativeCaptureTree.project(rawPeerNodes, sequence: seq, app: app,
                                                    width: width, height: height, scaleX: scaleX, scaleY: scaleY).tree
        } else {
            peerTree = nil
        }
        let viewport: [String: Any] = ["physicalSize": [width, height],
                                      "logicalSize": [Int(logicalWidth), Int(logicalHeight)],
                                      "orientation": width > height ? "landscape" : "portrait",
                                      "transform": [scaleX, 0, 0, scaleY, 0, 0]]
        for (index, point) in hitPoints {
            guard let bounds = nodes[index]["bounds"] as? [Int],
                  (try? NativeHitPointGuard.point(source: point, live: point, bounds: bounds, viewport: viewport)) != nil else {
                throw NativeObservationFailure.nodeInvalid
            }
        }
        return (Capture(sequence: seq, epoch: epoch,
                        app: foreground ? app : "unknown",
                        orientation: orientation, viewport: viewport, nodes: nodes, tree: tree, treeComplete: foreground, targets: targets,
                        nativeIdentities: nativeIdentities, hitPoints: hitPoints,
                        keyboardVisible: foreground ? keyboardVisible : nil, png: png), png, peerTree)
    }

    // This read proves only App context. It neither creates a UI observation
    // nor supplies capture-local targets that could authorize native input.
    func appContext(expectedEpoch: String) throws -> [String: Any] {
        dispatchPrecondition(condition: .onQueue(.main))
        guard !busy, try journal.epoch() == expectedEpoch else {
            throw ViloxError.invalid("App context unavailable")
        }
        let foreground = try ViloxNativeEvents.foreground(for: XCUIApplication(bundleIdentifier: current))
        guard try journal.epoch() == expectedEpoch else {
            throw ViloxError.invalid("App context changed")
        }
        return ["deviceId": journal.deviceId, "controllerBinding": journal.controller,
                "providerInstance": journal.providerInstance, "journalInstanceId": journal.journalInstance,
                "epoch": expectedEpoch, "appContext": foreground.boolValue ? current : "unknown"]
    }

    func candidate() throws -> [String: Any] {
        dispatchPrecondition(condition: .onQueue(.main))
        guard !busy else { throw NativeObservationFailure.busy }
        let epoch = try journal.epoch()
        let value: [AnyHashable: Any]
        do { value = try ViloxNativeEvents.candidate(for: XCUIApplication(bundleIdentifier: current)) }
        catch let error as NSError where error.domain == ViloxNativeErrorDomain &&
            error.code == ViloxNativeErrorCode.captureChanged.rawValue { throw NativeObservationFailure.captureChanged }
        catch { throw NativeObservationFailure.captureFailed }
        guard let geometry = value["geometry"] as? [String: Any],
              let foreground = geometry["foreground"] as? Bool,
              let logicalWidth = geometry["width"] as? Double, let logicalHeight = geometry["height"] as? Double,
              let width = value["width"] as? Int, let height = value["height"] as? Int,
              let nodes = value["nodes"] as? [[String: Any]],
              let keyboard = value["keyboardVisible"] as? Bool,
              logicalWidth > 0, logicalHeight > 0, width > 0, height > 0, width <= 40_000_000 / height,
              sequence < UInt64.max, epoch == (try journal.epoch()) else { throw NativeObservationFailure.captureShapeInvalid }
        let scaleX = Double(width) / logicalWidth, scaleY = Double(height) / logicalHeight
        guard abs(scaleX - scaleY) < 0.01 else { throw NativeObservationFailure.geometryInvalid }
        sequence += 1
        let projected = try NativeCaptureTree.project(nodes, sequence: String(sequence), app: current,
            width: width, height: height, scaleX: scaleX, scaleY: scaleY)
        var result: [String: Any] = ["source": ["journalInstanceId": journal.journalInstance, "controllerBinding": journal.controller],
            "captureSeq": String(sequence), "epoch": epoch, "providerInstance": journal.providerInstance,
            "appContext": foreground ? current : "unknown", "treeStructure": "hierarchical", "treeComplete": foreground,
            "tree": projected.tree, "viewport": ["physicalSize": [width, height],
                "logicalSize": [Int(logicalWidth), Int(logicalHeight)],
                "orientation": width > height ? "landscape" : "portrait", "transform": [scaleX, 0, 0, scaleY, 0, 0]]]
        if foreground { result["keyboardVisible"] = keyboard }
        return result
    }

    func observe() throws -> [String: Any] {
        dispatchPrecondition(condition: .onQueue(.main))
        guard !busy else { throw NativeObservationFailure.busy }
        let (frame, png, peerTree) = try capture(current)
        captures.append(frame)
        while captures.count > 8 || captures.reduce(0, { $0 + $1.png.count }) > 64 * 1024 * 1024 { captures.removeFirst() }
        var evidence: [String: Any] = ["method": frame.treeComplete ? "ios-xctest-bookends-v1" : "screen-only-v1",
                                        "source": ["journalInstanceId": journal.journalInstance, "controllerBinding": journal.controller]]
        if let peerTree { evidence["peerTree"] = peerTree }
        var observation: [String: Any] = ["capture": evidence, "treeStructure": "hierarchical", "treeComplete": frame.treeComplete,
                "tree": frame.tree, "screenshot": png.base64EncodedString(),
                "appContext": frame.app, "viewport": frame.viewport,
                "captureSeq": frame.sequence, "providerInstance": journal.providerInstance, "epoch": frame.epoch]
        // A screenshot without the configured App's AX hierarchy cannot prove
        // that the actual screen keyboard is absent. Preserve that unknown.
        if let keyboardVisible = frame.keyboardVisible { observation["keyboardVisible"] = keyboardVisible }
        return observation
    }

    private func logicalPoint(_ values: [Double], _ frame: Capture) throws -> CGPoint {
        guard values.count == 2, let size = frame.viewport["physicalSize"] as? [Int],
              let transform = frame.viewport["transform"] as? [Double],
              values.allSatisfy({ $0.isFinite }), values[0] >= 0, values[1] >= 0,
              values[0] < Double(size[0]), values[1] < Double(size[1]) else {
            throw ViloxError.invalid("coordinates outside capture")
        }
        return CGPoint(x: values[0] / transform[0], y: values[1] / transform[3])
    }

    private func selectedPoint(_ params: [String: Any], _ source: Capture, inputId: String) throws -> CGPoint {
        if let x = params["x"] as? Double, let y = params["y"] as? Double {
            return try logicalPoint([x, y], source)
        }
        guard let selector = params["selector"] as? [String: String], selector.count == 1,
              selector["nodeId"]?.isEmpty == false else {
            throw ViloxError.invalid("selector required")
        }
        let matches = source.nodes.filter { node in selector.allSatisfy { node[$0.key] as? String == $0.value } }
        guard matches.count == 1, matches[0]["enabled"] as? Bool == true,
              matches[0]["clickable"] as? Bool == true,
              matches[0]["visible"] as? Bool == true else { throw ViloxError.invalid("selector must match one hittable element") }
        let node = matches[0]
        guard let nodeID = node["nodeId"] as? String,
              let index = source.nodes.firstIndex(where: { $0["nodeId"] as? String == nodeID }),
              let target = source.targets[index] else {
            throw ViloxError.invalid("captured accessibility identity has no unique native binding")
        }
        let value = try ViloxNativeEvents.targetState(for: target, application: XCUIApplication(bundleIdentifier: source.app))
        guard let raw = value["node"] as? [String: Any],
              let identity = value["nativeIdentity"] as? String,
              let size = source.viewport["physicalSize"] as? [Int], size.count == 2,
              let transform = source.viewport["transform"] as? [Double], transform.count == 6 else {
            throw ViloxError.invalid("captured native target state unavailable")
        }
        let live = try NativeCaptureTree.project([raw], sequence: source.sequence, app: source.app,
                                                width: size[0], height: size[1], scaleX: transform[0], scaleY: transform[3]).nodes[0]
        let geometry = try ViloxNativeEvents.geometry(for: XCUIApplication(bundleIdentifier: source.app))
        guard let logical = source.viewport["logicalSize"] as? [Int], logical.count == 2,
              geometry["foreground"] as? Bool == true, geometry["orientation"] as? Int == source.orientation,
              geometry["width"] as? Double == Double(logical[0]), geometry["height"] as? Double == Double(logical[1]),
              source.epoch == (try journal.epoch()) else { throw ViloxError.invalid("application_or_geometry_changed") }
        let point = try NativeTargetGuard.point(source: node, live: live,
                                                sourceIdentity: source.nativeIdentities[index], liveIdentity: identity,
                                                sourcePoint: source.hitPoints[index], livePoint: value["hitPoint"] as? [Double],
                                                viewport: source.viewport)
        // Fixed geometric facts only: never log AX objects, labels or values.
        let nativeType = Int(node["class"] as? String ?? "") ?? 0
        let diagnosticBounds = (node["bounds"] as? [Int] ?? []).map(String.init).joined(separator: ",")
        let diagnosticTransform = (source.viewport["transform"] as? [Double] ?? []).map { String($0) }.joined(separator: ",")
        Self.inputLog.notice("event=selector_resolved input=\(inputId, privacy: .public) source=\(source.sequence, privacy: .public) type=\(nativeType) logical_point=(\(point.x),\(point.y)) bounds=\(diagnosticBounds, privacy: .public) transform=\(diagnosticTransform, privacy: .public)")
        return point
    }

    private func validateVisualPixels(_ source: Capture, bounds: [Int]) throws {
        guard source.epoch == (try journal.epoch()),
              let size = source.viewport["physicalSize"] as? [Int],
              let logical = source.viewport["logicalSize"] as? [Int] else { throw NativeVisualGuard.Failure.invalid }
        let value = try ViloxNativeEvents.screenshot(for: XCUIApplication(bundleIdentifier: source.app))
        guard let geometry = value["geometry"] as? [String: Any],
              geometry["foreground"] as? Bool == true,
              geometry["orientation"] as? Int == source.orientation,
              geometry["width"] as? Double == Double(logical[0]),
              geometry["height"] as? Double == Double(logical[1]),
              value["width"] as? Int == size[0], value["height"] as? Int == size[1],
              let png = value["png"] as? Data,
              source.epoch == (try journal.epoch()) else { throw NativeVisualGuard.Failure.invalid }
        guard try NativeVisualGuard.unchanged(source.png, png, width: size[0], height: size[1], bounds: bounds) else { throw NativeVisualGuard.Failure.changed }
    }

    private func prepare(_ operation: String, _ params: [String: Any], _ source: Capture, inputId: String) throws -> [Step] {
        func record(_ kind: String, point: CGPoint = .zero, end: CGPoint = .zero,
                    duration: Double = 0.025, text: String = "") throws -> Step {
            Step(record: try ViloxNativeEvents.record(forOperation: kind, point: point, end: end,
                                                     duration: duration, text: text, orientation: source.orientation),
                 contact: !["text", "replaceSelection", "caretEnd"].contains(kind))
        }
        switch operation {
        case "tap":
            let point = try selectedPoint(params, source, inputId: inputId)
            var tap = try record("tap", point: point)
            if let guardValue = params["visualGuard"] {
                guard let size = source.viewport["physicalSize"] as? [Int], let x = params["x"] as? Double, let y = params["y"] as? Double else { throw NativeVisualGuard.Failure.invalid }
                let bounds = try NativeVisualGuard.bounds(guardValue, width: size[0], height: size[1], x: x, y: y)
                // Record construction and all potentially slow preflight reads
                // finish first. Fresh pixel/geometry checks run immediately
                // before the one owned native dispatch, without a second tree.
                tap.before = { try self.validateVisualPixels(source, bounds: bounds) }
            }
            return [tap]
        case "type":
            guard let text = params["text"] as? String else { throw ViloxError.invalid("resolved text required") }
            let point = try selectedPoint(params, source, inputId: inputId)
            guard let selector = params["selector"] as? [String: String],
                  let index = source.nodes.firstIndex(where: { node in selector.allSatisfy { node[$0.key] as? String == $0.value } }) else {
                throw ViloxError.invalid("captured editable target required")
            }
            guard let target = source.targets[index] else { throw ViloxError.invalid("captured editable binding is ambiguous") }
            let app = XCUIApplication(bundleIdentifier: source.app)
            let original = try ViloxNativeEvents.textState(for: target, application: app)
            let replace = params["replace"] as? Bool ?? false
            let secure = original["secure"] as? Bool == true
            let expected = replace ? text : (original["value"] as? String ?? "") + text
            func focused() throws {
                let state = try ViloxNativeEvents.textState(for: target, application: app)
                guard state["focused"] as? Bool == true else { throw ViloxError.invalid("captured target lost native keyboard focus") }
            }
            var tap = try record("tap", point: point)
            tap.after = focused
            var select = try record(replace ? "replaceSelection" : "caretEnd")
            select.before = focused
            var steps = [tap, select]
            if replace {
                var clear = try record("text", text: XCUIKeyboardKey.delete.rawValue)
                clear.before = focused
                clear.after = {
                    let state = try ViloxNativeEvents.textState(for: target, application: app)
                    guard state["empty"] as? Bool == true else { throw ViloxError.invalid("native full-field clear was not confirmed") }
                }
                steps.append(clear)
            }
            if !text.isEmpty {
                var type = try record("text", text: text)
                type.before = focused
                type.after = {
                    let state = try ViloxNativeEvents.textState(for: target, application: app)
                    guard secure || state["value"] as? String == expected else { throw ViloxError.invalid("native text readback differs from requested value") }
                }
                steps.append(type)
            }
            return steps
        case "key":
            let text: String
            switch params["key"] as? String {
            case "Enter": text = "\n"
            case "Backspace": text = XCUIKeyboardKey.delete.rawValue
            default: throw ViloxError.invalid("key unsupported")
            }
            return [try record("text", text: text)]
        case "swipe", "gesture", "drag":
            guard let from = params["from"] as? [Double], let to = params["to"] as? [Double] else {
                throw ViloxError.invalid("gesture malformed")
            }
            let duration = (params["durationMs"] as? Double ?? 300) / 1000
            guard duration >= 0.05, duration <= 10 else { throw ViloxError.invalid("gesture duration outside budget") }
            return [try record(operation == "drag" ? "drag" : "swipe", point: logicalPoint(from, source), end: logicalPoint(to, source), duration: duration)]
        case "pinch":
            guard let scale = params["scale"] as? Double,
                  let size = source.viewport["physicalSize"] as? [Int],
                  let transform = source.viewport["transform"] as? [Double], scale.isFinite, (0.2...5).contains(scale) else {
                throw ViloxError.invalid("pinch malformed")
            }
            var bounds = [0.0, 0.0, Double(size[0]), Double(size[1])]
            let center: [Double]
            if let selector = params["selector"] as? [String: String] {
                _ = try selectedPoint(params, source, inputId: inputId)
                guard let node = source.nodes.first(where: { node in selector.allSatisfy { node[$0.key] as? String == $0.value } }),
                      let box = node["bounds"] as? [Int], box.count == 4 else { throw ViloxError.invalid("pinch target bounds unavailable") }
                bounds = box.map(Double.init)
                center = [(bounds[0] + bounds[2]) / 2, (bounds[1] + bounds[3]) / 2]
            } else if let coordinates = params["center"] as? [Double] { center = coordinates }
            else { throw ViloxError.invalid("pinch target or center required") }
            let point = try logicalPoint(center, source)
            let radius = min(center[0] - bounds[0] - 1, bounds[2] - center[0] - 1) / max(1, scale)
            let duration = (params["durationMs"] as? Double ?? 400) / 1000
            guard radius >= 2, (0.1...2).contains(duration) else { throw ViloxError.invalid("pinch span or duration outside budget") }
            return [Step(record: try ViloxNativeEvents.pinchRecord(atCenter: point, radius: radius / transform[0], scale: scale,
                                                                 duration: duration, orientation: source.orientation), contact: true)]
        default: throw ViloxError.invalid("operation unsupported")
        }
    }

    func execute(_ command: [String: Any], admitted: [String: Any], completion: @escaping ([String: Any]) -> Void) {
        dispatchPrecondition(condition: .onQueue(.main))
        let inputId = admitted["inputId"] as? String ?? ""
        func unknown() { var result = admitted; result["outcome"] = "unknown"; completion(result) }
        func reject(_ basis: String, releaseLane: Bool = false) {
            do {
                let result = try journal.finish(admitted, outcome: "rejected_before_effect", basis: basis)
                if releaseLane { busy = false }
                completion(result)
            }
            catch { unknown() }
        }
        guard !busy else { reject("native_lane_busy"); return }
        guard let operation = command["operation"] as? String, let params = command["params"] as? [String: Any],
              let target = params["app"] as? String, allowed.contains(target) else { reject("App outside explicit bootstrap scope"); return }
        if params["visualGuard"] != nil && (operation != "tap" || params["selector"] != nil) { reject("visual_guard_invalid"); return }
        let app = XCUIApplication(bundleIdentifier: target)
        if operation == "launch" || operation == "terminate" {
            busy = true
            do {
                if let arguments = params["arguments"] as? [String: String] { app.launchEnvironment = arguments }
                var lifecycle: [AnyHashable: Any] = [:]
                let dispatched = try journal.dispatch(admitted, activeContact: false) {
                    lifecycle = try ViloxNativeEvents.lifecycle(operation, application: app)
                }
                if !dispatched { reject("epoch_changed_before_lifecycle", releaseLane: true); return }
                guard lifecycle["dispatched"] as? Bool == true else { reject("lifecycle_precondition_rejected", releaseLane: true); return }
                try journal.progress(admitted, activeContact: false)
                if operation == "launch" { current = target }
                let confirmed = lifecycle["confirmed"] as? Bool == true
                let result = try journal.finish(admitted, outcome: confirmed ? "native_settled_ok" : "native_settled_error",
                                                basis: confirmed ? "xctest_lifecycle_return_and_final_process_state" : "xctest_lifecycle_completed_but_final_process_state_unconfirmed",
                                                partial: !confirmed)
                busy = false
                completion(result)
            } catch { unknown() }
            return
        }
        let steps: [Step]
        do {
            guard let observation = command["observation"] as? [String: Any],
                  let seq = observation["captureSeq"] as? String,
                  let source = captures.first(where: { $0.sequence == seq }),
                  source.epoch == (try journal.epoch()), source.app == target,
                  observation["providerInstance"] as? String == journal.providerInstance,
                  observation["appContext"] as? String == source.app,
                  observation["epoch"] as? String == source.epoch,
                  try jsonBytes(observation["viewport"] ?? [:]) == jsonBytes(source.viewport) else {
                reject("capture_identity_or_epoch_changed"); return
            }
            // Coordinate gestures and lifecycle actions have no native target
            // to resolve. Validate their actual foreground/geometry directly;
            // a full screenshot/tree capture is reserved for selector binding.
            let geometry = try ViloxNativeEvents.geometry(for: app)
            guard geometry["foreground"] as? Bool == true,
                  geometry["orientation"] as? Int == source.orientation,
                  let logical = source.viewport["logicalSize"] as? [Int], logical.count == 2,
                  geometry["width"] as? Double == Double(logical[0]),
                  geometry["height"] as? Double == Double(logical[1]),
                  source.epoch == (try journal.epoch()) else { reject("application_or_geometry_changed"); return }
            if operation == "background" {
                if let duration = params["durationMs"] as? Double, !duration.isFinite || duration < 0 || duration > 10000 || duration.rounded() != duration {
                    reject("background_duration_outside_budget"); return
                }
                background(app, params: params, admitted: admitted, completion: completion)
                return
            }
            steps = try prepare(operation, params, source, inputId: inputId)
        } catch { reject("native_preflight_rejected"); return }
        busy = true
        var completed = 0
        var finished = false
        func finishUnknown() {
            guard !finished else { return }
            finished = true
            // An unknown dispatch has no trustworthy completion. Keep the lane and journal open.
            unknown()
        }
        func finishKnownError(_ basis: String) {
            guard !finished else { return }
            do {
                let result = try journal.finish(admitted, outcome: completed == 0 ? "rejected_before_effect" : "native_settled_error",
                                                basis: basis, partial: completed > 0)
                finished = true; busy = false; completion(result)
            } catch { finishUnknown() }
        }
        func next() {
            guard !finished else { return }
            guard completed < steps.count else {
                do {
                    let result = try journal.finish(admitted, outcome: "native_settled_ok", basis: "all_xctest_event_completions_success_with_closed_paths")
                    finished = true; busy = false; completion(result)
                } catch { finishUnknown() }
                return
            }
            let step = steps[completed]
            let stepIndex = completed
            do { try step.before?() }
            catch { finishKnownError("captured_target_precondition_failed_between_completed_native_steps"); return }
            do {
                let dispatched = try journal.dispatch(admitted, activeContact: step.contact) {
                    Self.inputLog.notice("event=record_submit input=\(inputId, privacy: .public) step=\(stepIndex)")
                    _ = try ViloxNativeEvents.submitRecord(step.record, completion: { success, _ in
                        DispatchQueue.main.async {
                            Self.inputLog.notice("event=record_complete input=\(inputId, privacy: .public) step=\(stepIndex) success=\(success)")
                            guard !finished else { return }
                            guard success else { finishUnknown(); return }
                            completed += 1
                            do { try self.journal.progress(admitted, activeContact: false) }
                            catch { finishUnknown(); return }
                            do { try step.after?() }
                            catch { finishKnownError("completed_native_step_failed_focus_or_text_readback"); return }
                            next()
                        }
                    })
                }
                if !dispatched {
                    let result = try journal.finish(admitted, outcome: completed == 0 ? "rejected_before_effect" : "native_settled_error",
                                                    basis: "epoch_changed_between_completed_native_steps", partial: completed > 0)
                    finished = true; busy = false; completion(result)
                }
            } catch { finishUnknown() }
        }
        next()
    }

    private func background(_ app: XCUIApplication, params: [String: Any], admitted: [String: Any], completion: @escaping ([String: Any]) -> Void) {
        busy = true
        func unknown() { var result = admitted; result["outcome"] = "unknown"; completion(result) }
        func terminal(_ outcome: String, _ basis: String, partial: Bool = false) {
            do {
                let result = try journal.finish(admitted, outcome: outcome, basis: basis, partial: partial)
                busy = false; completion(result)
            } catch { unknown() }
        }
        do {
            var lifecycle: [AnyHashable: Any] = [:]
            guard try journal.dispatch(admitted, activeContact: false, body: { lifecycle = try ViloxNativeEvents.lifecycle("background", application: app) }) else {
                terminal("rejected_before_effect", "epoch_changed_before_home"); return
            }
            guard lifecycle["dispatched"] as? Bool == true else {
                terminal("rejected_before_effect", "home_precondition_rejected"); return
            }
            try journal.progress(admitted, activeContact: false)
            guard ViloxNativeEvents.confirmBackground(for: app) else {
                terminal("native_settled_error", "home_call_completed_but_background_state_unconfirmed; activation_not_dispatched", partial: true); return
            }
        } catch { unknown(); return }
        guard let duration = params["durationMs"] as? Double else {
            terminal("native_settled_ok", "home_call_completed_and_original_process_confirmed_background"); return
        }
        let deadline = ProcessInfo.processInfo.systemUptime + duration / 1000
        func resumeWhenDue() {
            do {
                guard admitted["epoch"] as? String == (try journal.epoch()) else {
                    terminal("native_settled_error", "epoch_changed_after_confirmed_background; activation_not_dispatched", partial: true); return
                }
                let remaining = deadline - ProcessInfo.processInfo.systemUptime
                if remaining > 0 {
                    DispatchQueue.main.asyncAfter(deadline: .now() + min(0.05, remaining), execute: resumeWhenDue)
                    return
                }
                var lifecycle: [AnyHashable: Any] = [:]
                guard try journal.dispatch(admitted, activeContact: false, body: { lifecycle = try ViloxNativeEvents.lifecycle("activate", application: app) }) else {
                    terminal("native_settled_error", "epoch_changed_after_confirmed_background; activation_not_dispatched", partial: true); return
                }
                guard lifecycle["dispatched"] as? Bool == true else {
                    terminal("native_settled_error", "original_background_process_unavailable; activation_not_dispatched", partial: true); return
                }
                try journal.progress(admitted, activeContact: false)
                guard lifecycle["confirmed"] as? Bool == true else {
                    terminal("native_settled_error", "activation_call_completed_but_foreground_state_unconfirmed", partial: true); return
                }
                terminal("native_settled_ok", "home_and_activate_calls_completed_with_original_process_background_then_foreground")
            } catch { unknown() }
        }
        resumeWhenDue()
    }
}

// Both bookends use this pure projection of their own frozen raw nodes. No
// snapshot/AX getter or native target binding belongs in this conversion.
private enum NativeCaptureTree {
    struct Projection {
        let nodes: [[String: Any]]
        let tree: [[String: Any]]
    }
    static func project(_ rawNodes: [[String: Any]], sequence: String, app: String,
                        width: Int, height: Int, scaleX: Double, scaleY: Double) throws -> Projection {
        guard rawNodes.count <= 10000 else { throw NativeObservationFailure.captureShapeInvalid }
        var nodes: [[String: Any]] = []
        var children: [[Int]] = []
        for (index, raw) in rawNodes.enumerated() {
            guard let bounds = raw["bounds"] as? [Double], bounds.count == 4,
                  let childIndices = raw["childIndices"] as? [Int] else { throw NativeObservationFailure.nodeInvalid }
            let scaled = [floor(bounds[0] * scaleX), floor(bounds[1] * scaleY), ceil(bounds[2] * scaleX), ceil(bounds[3] * scaleY)]
            guard scaled.allSatisfy({ $0.isFinite }) else { throw NativeObservationFailure.geometryInvalid }
            var node = raw
            node.removeValue(forKey: "childIndices")
            node["bounds"] = [Int(max(0, min(Double(width), scaled[0]))),
                              Int(max(0, min(Double(height), scaled[1]))),
                              Int(max(0, min(Double(width), scaled[2]))),
                              Int(max(0, min(Double(height), scaled[3])))]
            node["nodeId"] = sequence + ":" + String(index)
            node["package"] = app
            node["children"] = []
            nodes.append(node)
            children.append(childIndices)
        }
        var visited = Set<Int>()
        func branch(_ index: Int, depth: Int) throws -> [String: Any] {
            guard nodes.indices.contains(index), depth < 100, visited.insert(index).inserted else {
                throw NativeObservationFailure.hierarchyInvalid
            }
            var node = nodes[index]
            node["children"] = try children[index].map { try branch($0, depth: depth + 1) }
            return node
        }
        let tree = nodes.isEmpty ? [] : [try branch(0, depth: 0)]
        guard visited.count == nodes.count else { throw NativeObservationFailure.hierarchyInvalid }
        return Projection(nodes: nodes, tree: tree)
    }
}
