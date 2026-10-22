var checks = 0
func check(_ condition: @autoclosure () -> Bool, _ message: String) {
    precondition(condition(), message); checks += 1
}
func rejects(_ work: () throws -> Void) {
    do { try work(); preconditionFailure("invalid native hit point accepted") } catch { checks += 1 }
}
let viewport: [String: Any] = ["physicalSize": [1206, 2622], "transform": [3.0, 0, 0, 3.0, 0, 0]]
let bounds = [60, 2376, 1146, 2460]
let nativePoint = [360.0, 806.0]
let point = try NativeHitPointGuard.point(source: nativePoint, live: nativePoint, bounds: bounds, viewport: viewport)
check(point == CGPoint(x: 360, y: 806), "wide-row switch uses the native control point")
check(point.x != Double(bounds[0] + bounds[2]) / 6, "bounds center must not replace a native hit point")
for missing in [nil, [], [360], [360, 806, 0]] as [[Double]?] {
    rejects { _ = try NativeHitPointGuard.point(source: missing, live: nativePoint, bounds: bounds, viewport: viewport) }
    rejects { _ = try NativeHitPointGuard.point(source: nativePoint, live: missing, bounds: bounds, viewport: viewport) }
}
for invalid in [[Double.nan, 806], [360, Double.infinity], [19, 806], [382, 806], [360, 791], [360, 820], [-1, 806]] {
    rejects { _ = try NativeHitPointGuard.point(source: invalid, live: invalid, bounds: bounds, viewport: viewport) }
}
rejects { _ = try NativeHitPointGuard.point(source: nativePoint, live: [361, 806], bounds: bounds, viewport: viewport) }
rejects { _ = try NativeHitPointGuard.point(source: nativePoint, live: [360, 807], bounds: bounds, viewport: viewport) }
rejects { _ = try NativeHitPointGuard.point(source: [402, 806], live: [402, 806], bounds: [0, 0, 1300, 2622], viewport: viewport) }
rejects { _ = try NativeHitPointGuard.point(source: [360, 874], live: [360, 874], bounds: [0, 0, 1206, 2700], viewport: viewport) }
for invalidBounds in [[], [0, 0, 0, 10], [0, 0, 10], [0, 10, 20, 0]] {
    rejects { _ = try NativeHitPointGuard.point(source: nativePoint, live: nativePoint, bounds: invalidBounds, viewport: viewport) }
}
for transform in [[], [3, 0, 0, 3, 0], [0, 0, 0, 3, 0, 0], [3, 0, 0, -3, 0, 0], [3, 1, 0, 3, 0, 0], [3, 0, 0, 3, 1, 0], [Double.infinity, 0, 0, 3, 0, 0]] {
    rejects { _ = try NativeHitPointGuard.point(source: nativePoint, live: nativePoint, bounds: bounds,
                                             viewport: ["physicalSize": [1206, 2622], "transform": transform]) }
}
print("Swift captured hit-point dispatch guard: \(checks) production-function checks passed; no XCTest/device execution")
