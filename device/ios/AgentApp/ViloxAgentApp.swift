import SwiftUI

@main
struct ViloxAgentApp: App {
  @StateObject private var controller = TunnelController()
  @Environment(\.scenePhase) private var scenePhase
  var body: some Scene {
    WindowGroup {
      VStack(alignment: .leading, spacing: 20) {
        Text("Vilox Agent").font(.largeTitle.bold())
        Text(controller.summary).font(.headline)
        LabeledContent("Paired computer", value: controller.engine)
        LabeledContent("VPN", value: controller.vpnStatus)
        LabeledContent("HTTPS trust", value: "Managed separately on the computer")
        Text("The computer prepares and authorizes this iPhone connection. iOS may ask you to allow its VPN configuration once. Traffic from other apps may use the paired computer; iOS retains its system network exceptions.")
          .font(.callout).foregroundStyle(.secondary)
        if controller.canStop {
          Button("Stop this connection", role: .destructive) { controller.stopFromApp() }
            .buttonStyle(.borderedProminent)
        }
        Spacer()
      }
      .padding(28)
      .onAppear { controller.becameActive() }
      .onOpenURL { controller.openControlURL($0) }
      .onChange(of: scenePhase) { phase in if phase == .active { controller.becameActive() } }
    }
  }
}
