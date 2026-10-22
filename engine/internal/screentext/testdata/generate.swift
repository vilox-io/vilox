// Generate only the synthetic OCR test image; this does not capture a screen.
// xcrun swift generate.swift text.png
import AppKit
let image = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: 700, pixelsHigh: 180,
                            bitsPerSample: 8, samplesPerPixel: 4, hasAlpha: true,
                            isPlanar: false, colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0)!
NSGraphicsContext.saveGraphicsState()
NSGraphicsContext.current = NSGraphicsContext(bitmapImageRep: image)
NSColor.white.setFill()
NSRect(x: 0, y: 0, width: 700, height: 180).fill()
("VILOX SEARCH" as NSString).draw(at: NSPoint(x: 40, y: 65), withAttributes: [
    .font: NSFont.monospacedSystemFont(ofSize: 64, weight: .regular),
    .foregroundColor: NSColor.black
])
NSGraphicsContext.restoreGraphicsState()
try image.representation(using: .png, properties: [:])!.write(to: URL(fileURLWithPath: CommandLine.arguments[1]))
