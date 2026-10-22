import SwiftUI
import Darwin

@main
struct ViloxDemoApp: App {
    init() {
        _ = ProxyAuthentication.configuration
        print("Vilox Demo started")
        fflush(nil)
    }

    var body: some Scene {
        WindowGroup { ContentView() }
    }
}
