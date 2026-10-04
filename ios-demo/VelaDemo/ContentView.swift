import SwiftUI

struct ContentView: View {
    @State private var value = ""
    @State private var submitted = ""
    @State private var taps = 0

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(alignment: .leading, spacing: 18) {
                    Text("Vela device fixture")
                        .font(.title.bold())
                        .accessibilityIdentifier("vela-title")
                    Text("Owned offline fixture for input, semantic actions, scrolling, and state readback.")
                        .foregroundStyle(.secondary)
                    TextField("Enter test text", text: $value)
                        .textFieldStyle(.roundedBorder)
                        .accessibilityIdentifier("vela-input")
                    Text("Value: \(value)")
                        .accessibilityIdentifier("vela-echo")
                    Button("Submit") { submitted = value }
                        .buttonStyle(.borderedProminent)
                        .accessibilityIdentifier("vela-submit")
                    Text("Submitted: \(submitted)")
                        .accessibilityIdentifier("vela-submitted")
                    Button("Tap count: \(taps)") { taps += 1 }
                        .buttonStyle(.bordered)
                        .accessibilityIdentifier("vela-counter")
                    Divider()
                    ForEach(0..<30, id: \.self) { index in
                        HStack {
                            Text("Fixture row \(index)")
                            Spacer()
                            Image(systemName: "checkmark.circle")
                        }
                        .padding()
                        .background(.thinMaterial, in: RoundedRectangle(cornerRadius: 12))
                        .accessibilityElement(children: .combine)
                        .accessibilityIdentifier("vela-row-\(index)")
                    }
                }
                .padding(20)
            }
            .navigationTitle("Vela Demo")
        }
    }
}
