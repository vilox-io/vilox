import SwiftUI
import Darwin

@main
struct VelaDemoApp: App {
    init() {
        _ = ProxyAuthentication.configuration
        print("Vela Demo started")
        fflush(nil)
    }

    var body: some Scene {
        WindowGroup { ContentView() }
    }
}
