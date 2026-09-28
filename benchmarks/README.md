# Observation benchmark

Build TypeScript first. Run `node benchmarks/android-observation.mjs --home <runtime> --session <owned-session> --count 100 --label <build/backend> --output <new-report.json>`.

This samples an existing session; it does not install, launch, mutate proxies or create a second device owner. It preserves failed/partial attempts and records host RPC latency. A comparable result requires 100 observations, consistent scope, complete trees and no omitted nodes. This is an initial diagnostic gate, not a statistical guarantee.

Run backend variants serially on the same device/App/page. Compare mobilecli both with default idle and with idle disabled, original ARTEMIS helper, adapted helper and the gradation_air driver. Normalize tree scope, included fields, cached/fresh semantics, screen state and screenshots before comparing. The current script records MTest sessions only; external baseline adapters and physical-device results remain required. Removing old case sleeps is a separate business-level improvement.
