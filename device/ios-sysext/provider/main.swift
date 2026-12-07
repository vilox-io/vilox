import Foundation
import NetworkExtension

@main
enum CaptureProviderMain {
    static func main() {
        autoreleasepool {
            NEProvider.startSystemExtensionMode()
        }
        dispatchMain()
    }
}
