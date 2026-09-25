import AppKit
import Foundation

let size = 1024
let bitmap = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: size, pixelsHigh: size, bitsPerSample: 8, samplesPerPixel: 4, hasAlpha: true, isPlanar: false, colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0)!
let context = NSGraphicsContext(bitmapImageRep: bitmap)!
NSGraphicsContext.saveGraphicsState()
NSGraphicsContext.current = context
context.imageInterpolation = .high
let bounds = NSRect(x: 0, y: 0, width: size, height: size)
NSColor.clear.setFill()
bounds.fill()
let background = NSBezierPath(roundedRect: NSRect(x: 36, y: 36, width: 952, height: 952), xRadius: 220, yRadius: 220)
NSGradient(starting: NSColor(srgbRed: 0.09, green: 0.17, blue: 0.29, alpha: 1), ending: NSColor(srgbRed: 0.13, green: 0.32, blue: 0.52, alpha: 1))!.draw(in: background, angle: -35)
background.addClip()
let glow = NSBezierPath(ovalIn: NSRect(x: 505, y: 530, width: 540, height: 540))
NSColor(srgbRed: 0.35, green: 0.59, blue: 0.91, alpha: 0.10).setFill()
glow.fill()
func bar(x: CGFloat, y: CGFloat, width: CGFloat, height: CGFloat, color: NSColor) {
  let path = NSBezierPath(roundedRect: NSRect(x: x, y: y, width: width, height: height), xRadius: 45, yRadius: 45)
  color.setFill()
  path.fill()
}
bar(x: 246, y: 287, width: 130, height: 455, color: NSColor(srgbRed: 0.78, green: 0.87, blue: 1, alpha: 1))
bar(x: 447, y: 202, width: 130, height: 630, color: NSColor(srgbRed: 0.36, green: 0.61, blue: 1, alpha: 1))
bar(x: 648, y: 336, width: 130, height: 360, color: NSColor(srgbRed: 0.56, green: 0.87, blue: 0.79, alpha: 1))
context.flushGraphics()
NSGraphicsContext.restoreGraphicsState()

let root = URL(fileURLWithPath: FileManager.default.currentDirectoryPath)
let iconSet = root.appendingPathComponent("assets/MTest.iconset")
try FileManager.default.createDirectory(at: iconSet, withIntermediateDirectories: true)
let png = iconSet.appendingPathComponent("icon_512x512@2x.png")
try bitmap.representation(using: .png, properties: [:])!.write(to: png)
for (points, scale) in [(16,1),(16,2),(32,1),(32,2),(128,1),(128,2),(256,1),(256,2),(512,1)] {
  let name = scale == 2 ? "icon_\(points)x\(points)@2x.png" : "icon_\(points)x\(points).png"
  let output = iconSet.appendingPathComponent(name)
  let process = Process()
  process.executableURL = URL(fileURLWithPath: "/usr/bin/sips")
  process.arguments = ["-z", String(points * scale), String(points * scale), png.path, "--out", output.path]
  process.standardOutput = FileHandle.nullDevice
  try process.run()
  process.waitUntilExit()
  guard process.terminationStatus == 0 else { throw NSError(domain: "MTestIcon", code: Int(process.terminationStatus)) }
}
let compile = Process()
compile.executableURL = URL(fileURLWithPath: "/usr/bin/iconutil")
compile.arguments = ["-c", "icns", iconSet.path, "-o", root.appendingPathComponent("assets/MTest.icns").path]
try compile.run()
compile.waitUntilExit()
guard compile.terminationStatus == 0 else { throw NSError(domain: "MTestIcon", code: Int(compile.terminationStatus)) }
try FileManager.default.removeItem(at: iconSet)
print("Built assets/MTest.icns")
