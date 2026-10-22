import Foundation

/// Runtime identity is independent of the generated source/schema identities.
enum RuntimeIdentity {
    static var kind: String {
#if targetEnvironment(simulator)
        return "simulator"
#else
        return "physical"
#endif
    }
    static var architectures: [String] {
#if arch(arm64)
        return ["arm64"]
#elseif arch(x86_64)
        return ["x86_64"]
#else
        return []
#endif
    }
    static func platformIdentity() throws -> String {
#if targetEnvironment(simulator)
        guard let raw = ProcessInfo.processInfo.environment["SIMULATOR_UDID"],
              let id = UUID(uuidString: raw), id.uuidString == raw else {
            throw ViloxError.invalid("selected CoreSimulator identity unavailable")
        }
        return "ios:simulator:" + id.uuidString
#else
        return "bootstrap-bound"
#endif
    }
}
