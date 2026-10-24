#!/usr/bin/env python3
"""Run the actual Swift pixel guard against local CoreGraphics PNGs, without XCTest/devices."""
from pathlib import Path
import subprocess
import tempfile

source = (Path(__file__).resolve().parent.parent / 'Runner/NativeExecutor.swift').read_text()
start = '// Physical pixel regions use exclusive right/bottom edges, without tolerance.'
end = '/// Captures and SDK calls belong to one replaceable execution session.'
if source.count(start) != 1 or source.count(end) != 1:
    raise SystemExit('Swift visual guard source boundary changed')
guard = source.split(start, 1)[1].split(end, 1)[0]
checks = r'''
func png(_ pixels: [UInt8], width: Int = 4, height: Int = 4) -> Data {
    let provider = CGDataProvider(data: Data(pixels) as CFData)!
    let image = CGImage(width: width, height: height, bitsPerComponent: 8, bitsPerPixel: 32, bytesPerRow: width * 4,
        space: CGColorSpaceCreateDeviceRGB(), bitmapInfo: CGBitmapInfo(rawValue: CGImageAlphaInfo.premultipliedLast.rawValue | CGBitmapInfo.byteOrder32Big.rawValue),
        provider: provider, decode: nil, shouldInterpolate: false, intent: .defaultIntent)!
    let output = NSMutableData()
    let destination = CGImageDestinationCreateWithData(output, "public.png" as CFString, 1, nil)!
    CGImageDestinationAddImage(destination, image, nil)
    precondition(CGImageDestinationFinalize(destination))
    return output as Data
}
func rejects(_ work: () throws -> Void) { do { try work(); preconditionFailure("invalid guard accepted") } catch {} }
let region = try NativeVisualGuard.bounds(["bounds": [0, 0, 2, 2]], width: 4, height: 4, x: 1, y: 1)
precondition(region == [0, 0, 2, 2])
for invalid in [[-1, 0, 2, 2], [0, 0, 5, 2], [0, 0, 0, 2], [0, 0, 2], [0.0, 0.5, 2.0, 2.0]] {
    rejects { _ = try NativeVisualGuard.bounds(["bounds": invalid], width: 4, height: 4, x: 1, y: 1) }
}
rejects { _ = try NativeVisualGuard.bounds(["bounds": [false, 0, 2, 2]], width: 4, height: 4, x: 1, y: 1) }
rejects { _ = try NativeVisualGuard.bounds(["bounds": [0, 0, 2, 2]], width: 4, height: 4, x: 2, y: 1) }
rejects { _ = try NativeVisualGuard.bounds(["bounds": [0, 0, 2, 2], "extra": true], width: 4, height: 4, x: 1, y: 1) }
let rgba: [UInt8] = [40, 80, 120, 255]
let bytes = Array(repeating: rgba, count: 16).flatMap { $0 }
let original = png(bytes)
let same = try NativeVisualGuard.unchanged(original, original, width: 4, height: 4, bounds: region)
precondition(same)
var outside = bytes; outside[15 * 4] = 100
let unaffected = try NativeVisualGuard.unchanged(original, png(outside), width: 4, height: 4, bounds: region)
precondition(unaffected)
var inside = bytes; inside[0] = 100
let changed = try NativeVisualGuard.unchanged(original, png(inside), width: 4, height: 4, bounds: region)
precondition(!changed)
rejects { _ = try NativeVisualGuard.unchanged(original, original, width: 5, height: 4, bounds: region) }
rejects { _ = try NativeVisualGuard.unchanged(original, original, width: 4096, height: 4096, bounds: [0, 0, 4096, 4096]) }
print("Swift visual guard real PNG checks passed")
'''
with tempfile.TemporaryDirectory(prefix='vilox-visual-guard-') as directory:
    path = Path(directory)
    main = path / 'main.swift'
    main.write_text('import Foundation\nimport CoreGraphics\nimport ImageIO\n' + guard + checks)
    binary = path / 'check'
    subprocess.run(['xcrun', 'swiftc', '-warnings-as-errors', str(main), '-framework', 'Foundation',
                    '-framework', 'CoreGraphics', '-framework', 'ImageIO', '-o', str(binary)], check=True)
    subprocess.run([str(binary)], check=True)
