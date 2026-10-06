import SwiftUI

@main
struct VelaDemoApp: App {
    init() { _ = ProxyAuthentication.configuration }

    var body: some Scene {
        WindowGroup { ContentView() }
    }
}
