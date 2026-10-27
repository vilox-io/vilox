
func requireCapture(_ condition: @autoclosure () -> Bool, _ message: String) {
    precondition(condition(), message)
}
func rejectCapture(_ expected: NativeObservationFailure, _ work: () throws -> Void) {
    do { try work(); preconditionFailure("invalid capture accepted") }
    catch let failure as NativeObservationFailure { precondition(failure == expected) }
    catch { preconditionFailure("wrong capture error") }
}
func rawNode(_ text: String, bounds: [Double], children: [Int] = []) -> [String: Any] {
    ["id": "fixture-id", "class": "fixture", "text": text, "label": "", "placeholder": "",
     "bounds": bounds, "sensitive": false, "enabled": false, "visible": false,
     "focused": false, "checked": false, "childIndices": children]
}
let beforeNodes = [rawNode("", bounds: [-1.5, 2.2, 50, 30], children: [1]), rawNode("before child", bounds: [1, 3, 10, 15])]
let afterNodes = [rawNode("after root", bounds: [0, 2, 25, 20], children: [1]), rawNode("after child", bounds: [2, 4, 11, 16])]
private let mainProjection = try NativeCaptureTree.project(beforeNodes, sequence: "7", app: "fixture.app", width: 80, height: 60, scaleX: 2, scaleY: 2)
private let peerProjection = try NativeCaptureTree.project(afterNodes, sequence: "7", app: "fixture.app", width: 80, height: 60, scaleX: 2, scaleY: 2)
let mainRoot = mainProjection.tree[0], peerRoot = peerProjection.tree[0]
requireCapture(mainRoot["text"] as? String == "" && peerRoot["text"] as? String == "after root", "each tree preserves its own actual text, including known empty")
requireCapture(mainRoot["bounds"] as? [Int] == [0, 4, 80, 60], "main geometry uses its own bounds and the common PNG frame")
requireCapture(peerRoot["bounds"] as? [Int] == [0, 4, 50, 40], "peer geometry uses its own bounds and the same projection")
let mainChildren = mainRoot["children"] as! [[String: Any]], peerChildren = peerRoot["children"] as! [[String: Any]]
requireCapture(mainChildren[0]["text"] as? String == "before child" && peerChildren[0]["text"] as? String == "after child", "peer hierarchy is not cloned from main")
requireCapture(mainRoot["nodeId"] as? String == "7:0" && peerChildren[0]["nodeId"] as? String == "7:1", "both materialized sides use the same capture-local occurrence key")
requireCapture(mainRoot["package"] as? String == "fixture.app", "existing package binding is preserved")
for key in ["enabled", "visible", "focused", "checked", "sensitive"] {
    requireCapture(mainRoot[key] as? Bool == false, "known false must remain present")
}
requireCapture(mainRoot["hint"] == nil && mainRoot["role"] == nil && mainRoot["inputProtection"] == nil, "optional unavailable facts are not invented")
requireCapture(beforeNodes[0]["childIndices"] as? [Int] == [1] && beforeNodes[0]["nodeId"] == nil, "projection does not mutate the raw materialized source")
var readinessNode = rawNode("readiness", bounds: [0, 0, 10, 10])
readinessNode["unavailableFields"] = ["clickable"]
private let readinessProjection = try NativeCaptureTree.project([readinessNode], sequence: "9", app: "fixture.app", width: 80, height: 60, scaleX: 1, scaleY: 1)
requireCapture(readinessProjection.tree[0]["clickable"] == nil && readinessProjection.tree[0]["unavailableFields"] as? [String] == ["clickable"], "candidate projection preserves unknown clickability without making it false")
rejectCapture(.hierarchyInvalid) { _ = try NativeCaptureTree.project([rawNode("cycle", bounds: [0, 0, 1, 1], children: [0])], sequence: "7", app: "a", width: 80, height: 60, scaleX: 1, scaleY: 1) }
rejectCapture(.hierarchyInvalid) { _ = try NativeCaptureTree.project([rawNode("orphan root", bounds: [0, 0, 1, 1]), rawNode("orphan", bounds: [0, 0, 1, 1])], sequence: "7", app: "a", width: 80, height: 60, scaleX: 1, scaleY: 1) }
rejectCapture(.geometryInvalid) { _ = try NativeCaptureTree.project([rawNode("invalid", bounds: [.nan, 0, 1, 1])], sequence: "7", app: "a", width: 80, height: 60, scaleX: 1, scaleY: 1) }
rejectCapture(.nodeInvalid) { _ = try NativeCaptureTree.project([["bounds": [0.0, 1.0]]], sequence: "7", app: "a", width: 80, height: 60, scaleX: 1, scaleY: 1) }
rejectCapture(.captureShapeInvalid) { _ = try NativeCaptureTree.project(Array(repeating: rawNode("large", bounds: [0, 0, 1, 1]), count: 10001), sequence: "7", app: "a", width: 80, height: 60, scaleX: 1, scaleY: 1) }

// Execute the production observe body. The capture boundary is controlled here,
// not the wire assembly being tested, and no AX/XCTest implementation is loaded.
struct CaptureFixture {
    let sequence: String
    let sessionId: String
    let app: String
    let viewport: [String: Any]
    let tree: [[String: Any]]
    let treeComplete: Bool
    let keyboardVisible: Bool?
    let png: Data
}
struct SessionFixture { let id = "actual-session-fixture" }
final class ObserveFixture {
    let session = SessionFixture()
    func checkReadable() throws {}
    let current = "fixture.app"
    var captures: [CaptureFixture] = []
    var calls = 0
    var sample: (CaptureFixture, Data, [[String: Any]]?)
    init(_ sample: (CaptureFixture, Data, [[String: Any]]?)) { self.sample = sample }
    func capture(_ app: String, projection: String) throws -> (CaptureFixture, Data, [[String: Any]]?) {
        calls += 1
        precondition(app == current)
        return sample
    }
// PRODUCTION_OBSERVE
}
let png = Data([1, 2, 3])
let frame = CaptureFixture(sequence: "7", sessionId: "actual-session-fixture", app: "fixture.app", viewport: ["physicalSize": [80, 60]], tree: mainProjection.tree, treeComplete: true, keyboardVisible: false, png: png)
let fixture = ObserveFixture((frame, png, peerProjection.tree))
let output = try fixture.observe(projection: "combined")
let evidence = output["capture"] as! [String: Any]
requireCapture(evidence["method"] as? String == "ios-xctest-bookends-v1", "foreground method is explicit")
let source = evidence["source"] as! [String: String]
requireCapture(source == ["sessionId": fixture.session.id] && output["sessionId"] as? String == fixture.session.id,
               "capture and native target scope come from the actual session")
let outputMain = output["tree"] as! [[String: Any]], outputPeer = evidence["peerTree"] as! [[String: Any]]
requireCapture(outputMain[0]["text"] as? String == "" && outputPeer[0]["text"] as? String == "after root", "actual observe body publishes the supplied distinct peer while preserving main")
requireCapture(output["keyboardVisible"] as? Bool == false && fixture.calls == 1 && fixture.captures.count == 1, "one capture and known false keyboard preserve the original cache boundary")
let wire = try JSONSerialization.data(withJSONObject: output)
let decoded = try JSONSerialization.jsonObject(with: wire) as! [String: Any]
requireCapture((decoded["capture"] as? [String: Any])?["peerTree"] != nil, "actual peer survives Foundation JSON")
let screenFrame = CaptureFixture(sequence: "8", sessionId: "actual-session-fixture", app: "unknown", viewport: ["physicalSize": [80, 60]], tree: [], treeComplete: false, keyboardVisible: nil, png: png)
let screen = try ObserveFixture((screenFrame, png, nil)).observe(projection: "combined")
let screenEvidence = screen["capture"] as! [String: Any]
requireCapture(screenEvidence["method"] as? String == "screen-only-v1" && screenEvidence["peerTree"] == nil, "screen-only never publishes fabricated peer samples")
requireCapture((screen["tree"] as? [[String: Any]])?.isEmpty == true && screen["treeComplete"] as? Bool == false && screen["keyboardVisible"] == nil, "screen-only remains incomplete with unknown keyboard")
let treeOutput = try ObserveFixture((frame, Data(), peerProjection.tree)).observe(projection: "tree")
requireCapture(treeOutput["screenshot"] == nil && treeOutput["tree"] != nil, "tree projection omits pixels")
requireCapture((treeOutput["capture"] as? [String: Any])?["method"] as? String == "tree-only-v1", "tree method is explicit")
requireCapture((treeOutput["capture"] as? [String: Any])?["peerTree"] == nil, "tree projection does not publish an image bookend")
let pixelOutput = try ObserveFixture((frame, png, nil)).observe(projection: "pixels")
requireCapture(pixelOutput["screenshot"] != nil && pixelOutput["tree"] == nil && pixelOutput["treeComplete"] == nil && pixelOutput["keyboardVisible"] == nil, "pixels projection does not claim semantic facts")
requireCapture((pixelOutput["capture"] as? [String: Any])?["method"] as? String == "pixels-only-v1", "pixel method is explicit")
print("Swift capture bookends: production tree projection and observe wire checks passed; no XCTest/device execution")

// Actual Objective-C producer -> actual Swift projection -> actual native schema.
if CommandLine.arguments.count == 3 {
    let raw = try jsonObject(Data(contentsOf: URL(fileURLWithPath: CommandLine.arguments[1])))
    let projected = try NativeCaptureTree.project([raw], sequence: "projection", app: "fixture.app", width: 80, height: 60, scaleX: 1, scaleY: 1)
    let validator = try SchemaValidator(url: URL(fileURLWithPath: CommandLine.arguments[2]))
    try validator.validate("UINode", projected.tree[0])
    var invalid = projected.tree[0]
    invalid.removeValue(forKey: "enabled")
    do { try validator.validate("UINode", invalid); preconditionFailure("required enabled omission accepted") }
    catch is ViloxError {}
    print("Scalar producer/projection/native schema: actual required fields preserved, omitted enabled rejected")
}
