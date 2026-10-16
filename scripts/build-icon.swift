import AppKit
import Foundation

let root = URL(fileURLWithPath: FileManager.default.currentDirectoryPath)
let source = root.appendingPathComponent("skills/vilox-testing/assets/vilox-icon.png")
guard let bitmap = NSBitmapImageRep(data: try Data(contentsOf: source)),
      bitmap.pixelsWide == 1024, bitmap.pixelsHigh == 1024,
      let pixels = bitmap.representation(using: .png, properties: [:]) else {
  throw NSError(domain: "ViloxIcon", code: 1, userInfo: [NSLocalizedDescriptionKey: "Expected the selected 1024x1024 Vilox PNG at \(source.path)"])
}
let iconSet = root.appendingPathComponent("assets/Vilox.iconset")
try FileManager.default.createDirectory(at: iconSet, withIntermediateDirectories: true)
let png = iconSet.appendingPathComponent("icon_512x512@2x.png")
try pixels.write(to: png)
for (points, scale) in [(16,1),(16,2),(32,1),(32,2),(128,1),(128,2),(256,1),(256,2),(512,1)] {
  let name = scale == 2 ? "icon_\(points)x\(points)@2x.png" : "icon_\(points)x\(points).png"
  let output = iconSet.appendingPathComponent(name)
  let process = Process()
  process.executableURL = URL(fileURLWithPath: "/usr/bin/sips")
  process.arguments = ["-z", String(points * scale), String(points * scale), png.path, "--out", output.path]
  process.standardOutput = FileHandle.nullDevice
  try process.run()
  process.waitUntilExit()
  guard process.terminationStatus == 0 else { throw NSError(domain: "ViloxIcon", code: Int(process.terminationStatus)) }
}
let compile = Process()
compile.executableURL = URL(fileURLWithPath: "/usr/bin/iconutil")
compile.arguments = ["-c", "icns", iconSet.path, "-o", root.appendingPathComponent("assets/Vilox.icns").path]
try compile.run()
compile.waitUntilExit()
guard compile.terminationStatus == 0 else { throw NSError(domain: "ViloxIcon", code: Int(compile.terminationStatus)) }
try FileManager.default.removeItem(at: iconSet)
print("Built assets/Vilox.icns")
