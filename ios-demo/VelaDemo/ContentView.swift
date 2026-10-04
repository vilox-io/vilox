import SwiftUI

struct ContentView: View {
    @State private var value = ""
    @State private var submitted = ""
    @State private var taps = 0
    @FocusState private var inputFocused: Bool
    private let velaPink = Color(red: 251 / 255, green: 114 / 255, blue: 153 / 255)
    private let velaNavy = Color(red: 24 / 255, green: 32 / 255, blue: 52 / 255)

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 16) {
                Text("Vela Demo")
                    .font(.system(size: 28, weight: .bold))
                    .foregroundStyle(velaNavy)
                    .accessibilityIdentifier("vela-title")
                Text("Cross-platform provider contract")
                    .font(.system(size: 15))
                    .foregroundStyle(.secondary)
                    .accessibilityIdentifier("vela-subtitle")
                TextField("Enter test text", text: $value)
                    .textFieldStyle(.roundedBorder)
                    .font(.system(size: 17))
                    .focused($inputFocused)
                    .accessibilityIdentifier("vela-input")
                Text("Value: \(value)")
                    .foregroundStyle(Color(red: 64 / 255, green: 80 / 255, blue: 106 / 255))
                    .accessibilityIdentifier("vela-echo")
                Button("Submit") {
                    submitted = value
                    inputFocused = false
                }
                    .frame(maxWidth: .infinity)
                    .buttonStyle(.borderedProminent)
                    .tint(velaPink)
                    .accessibilityIdentifier("vela-submit")
                Text("Submitted: \(submitted)")
                    .foregroundStyle(Color(red: 64 / 255, green: 80 / 255, blue: 106 / 255))
                    .accessibilityIdentifier("vela-submitted")
                Button("Tap count: \(taps)") { taps += 1 }
                    .frame(maxWidth: .infinity)
                    .buttonStyle(.bordered)
                    .tint(Color(red: 36 / 255, green: 89 / 255, blue: 166 / 255))
                    .accessibilityIdentifier("vela-counter")
                Text("Scrollable fixtures")
                    .font(.headline)
                    .foregroundStyle(velaNavy)
                    .padding(.top, 8)
                ForEach(0..<12, id: \.self) { index in
                    Text("Fixture row \(index)")
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(16)
                        .background(.white, in: RoundedRectangle(cornerRadius: 12))
                        .overlay(RoundedRectangle(cornerRadius: 12).stroke(Color(red: 222 / 255, green: 227 / 255, blue: 236 / 255)))
                        .accessibilityIdentifier("vela-row-\(index)")
                }
            }
            .padding(20)
        }
        .background(Color(red: 244 / 255, green: 246 / 255, blue: 250 / 255))
        .accessibilityIdentifier("vela-list")
    }
}
