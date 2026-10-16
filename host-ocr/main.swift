import Foundation
import Vision
import CoreML
import ImageIO
import CryptoKit

let inputLimit = 24 * 1024 * 1024
func fail(_ code: String) -> Never {
    let data = try! JSONSerialization.data(withJSONObject: ["protocolVersion": 1, "status": "failed", "code": code], options: [.sortedKeys])
    FileHandle.standardOutput.write(data); FileHandle.standardOutput.write(Data([10])); exit(1)
}
struct Config: Codable {
    let provider: String
    let languages: [String]
    let recognitionLevel: String
    let revision: Int
    let languageCorrection: Bool
    let minimumTextHeight: Double
}
struct Envelope: Decodable { let protocolVersion: Int; let operation: String; let config: Config; let pngBase64: String? }
let data = FileHandle.standardInput.readData(ofLength: inputLimit + 1)
guard data.count <= inputLimit else { fail("INPUT_LIMIT") }
guard let object = try? JSONSerialization.jsonObject(with: data) as? [String: Any], Set(object.keys).isSubset(of: ["protocolVersion", "operation", "config", "pngBase64"]), let configObject = object["config"] as? [String: Any], Set(configObject.keys) == Set(["provider", "languages", "recognitionLevel", "revision", "languageCorrection", "minimumTextHeight"]), let input = try? JSONDecoder().decode(Envelope.self, from: data), input.protocolVersion == 1 else { fail("INPUT_INVALID") }
let c = input.config
guard c.provider == "apple-vision", ["fast", "accurate"].contains(c.recognitionLevel), !c.languages.isEmpty, c.languages.count <= 16, Set(c.languages).count == c.languages.count, c.minimumTextHeight.isFinite, c.minimumTextHeight >= 0, c.minimumTextHeight <= 1 else { fail("CONFIG_INVALID") }
guard VNRecognizeTextRequest.supportedRevisions.contains(c.revision) else { fail("REVISION_UNSUPPORTED") }
let request = VNRecognizeTextRequest()
request.revision = c.revision
request.recognitionLevel = c.recognitionLevel == "accurate" ? .accurate : .fast
request.usesLanguageCorrection = c.languageCorrection
request.minimumTextHeight = Float(c.minimumTextHeight)
guard let languages = try? request.supportedRecognitionLanguages() else { fail("CAPABILITY_UNAVAILABLE") }
guard c.languages.allSatisfy({ languages.contains($0) }) else { fail("LANGUAGE_UNSUPPORTED") }
request.recognitionLanguages = c.languages
let version = ProcessInfo.processInfo.operatingSystemVersion
let hostVersion = "\(version.majorVersion).\(version.minorVersion).\(version.patchVersion)"
if input.operation == "capabilities" {
    let result: [String: Any] = ["protocolVersion": 1, "status": "completed", "hostVersion": hostVersion, "revisions": Array(VNRecognizeTextRequest.supportedRevisions), "languages": languages]
    guard let output = try? JSONSerialization.data(withJSONObject: result, options: [.sortedKeys]), output.count <= 1024 * 1024 else { fail("OUTPUT_LIMIT") }
    FileHandle.standardOutput.write(output); FileHandle.standardOutput.write(Data([10])); exit(0)
}
guard input.operation == "recognize", let base64 = input.pngBase64, let png = Data(base64Encoded: base64), png.count <= 16 * 1024 * 1024, png.starts(with: [137,80,78,71,13,10,26,10]), let source = CGImageSourceCreateWithData(png as CFData, nil), CGImageSourceGetCount(source) == 1, let properties = CGImageSourceCopyPropertiesAtIndex(source, 0, nil) as? [CFString: Any], let width = properties[kCGImagePropertyPixelWidth] as? Int, let height = properties[kCGImagePropertyPixelHeight] as? Int, width > 0, height > 0, width <= 16384, height <= 16384, width * height <= 16000000 else { fail("IMAGE_INVALID") }
// Set after revision/language configuration so nested requests inherit it.
request.usesCPUOnly = true
// Freeze the executor for this one-shot host process. The Vision revision,
// recognition level and language priority remain exactly the requested values.
if #available(macOS 14.0, *) {
    guard let stages = try? request.supportedComputeStageDevices, !stages.isEmpty else { fail("COMPUTE_UNAVAILABLE") }
    for (stage, devices) in stages {
        guard let cpu = devices.first(where: { if case .cpu = $0 { return true }; return false }) else { fail("COMPUTE_UNAVAILABLE") }
        request.setComputeDevice(cpu, for: stage)
    }
} else {
    request.usesCPUOnly = true
}
let handler = VNImageRequestHandler(data: png, orientation: .up)
do { try handler.perform([request]) } catch { fail("RECOGNITION_FAILED") }
let observations = request.results ?? []
guard observations.count <= 2048 else { fail("LINE_LIMIT") }
var lines: [[String: Any]] = []
for observation in observations {
    guard let candidate = observation.topCandidates(1).first else { continue }
    guard !candidate.string.isEmpty, candidate.string.utf8.count <= 8192 else { fail("TEXT_LIMIT") }
    let box = observation.boundingBox
    let x = box.minX * Double(width), y = (1 - box.maxY) * Double(height)
    let w = box.width * Double(width), h = box.height * Double(height)
    guard [x,y,w,h].allSatisfy({ $0.isFinite }), abs(x) <= Double(width), abs(y) <= Double(height), w > 0, h > 0, w <= Double(width) * 2, h <= Double(height) * 2 else { fail("GEOMETRY_INVALID") }
    let ix = max(0, x), iy = max(0, y)
    let iw = min(Double(width), x + w) - ix, ih = min(Double(height), y + h) - iy
    guard iw > 0, ih > 0 else { fail("GEOMETRY_INVALID") }
    let clipped = x < 0 || y < 0 || x + w > Double(width) || y + h > Double(height)
    lines.append(["text": candidate.string, "confidence": Double(candidate.confidence), "rawBounds": ["x":x,"y":y,"width":w,"height":h], "bounds": ["x":ix,"y":iy,"width":iw,"height":ih], "geometry": clipped ? "clipped-to-image" : "full", "readonlyOnly": clipped])
}
let result: [String: Any] = ["protocolVersion":1,"status":"completed","computeDevice":"cpu","hostVersion":hostVersion,"revision":request.revision,"config":configObject,"imageHash":SHA256.hash(data:png).map { String(format:"%02x",$0) }.joined(),"pixelWidth":width,"pixelHeight":height,"lines":lines]
guard let output = try? JSONSerialization.data(withJSONObject: result, options: [.sortedKeys]), output.count <= 1024 * 1024 else { fail("OUTPUT_LIMIT") }
FileHandle.standardOutput.write(output); FileHandle.standardOutput.write(Data([10]))
