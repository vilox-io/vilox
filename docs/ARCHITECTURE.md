# Desktop-first product architecture

The initial product is a self-contained Mac desktop application. A separately deployed browser product is not a first-release requirement. React is the renderer technology, not a requirement that users open a browser.

## Source-backed comparison (2026-09-23)

| Reference | Inspected implementation |
|---|---|
| Midscene Studio | Electron + React: `apps/studio/package.json`, commit `d9d728479423a7e839b51f9e6e66275b63c83964` |
| UI-TARS Desktop | Electron + React; Electron build configuration: `apps/ui-tars`, commit `c2ad42e3eb9b27830db41a3e6f51ca7179d9b168` |
| GoblinX | Tauri 2, Vue 3 and Rust shell: local `desktop/`, commit `b06a398342a5d33400caa2f03f6838d6e5f600d3` |
| Artemis | Python execution, Angular showcase UI and CLI: commit `371aa6df56880643da57b30da936e9812fb0ec66` |
| FinalRun | TypeScript CLI and React report application: commit `1269199f92246e7254a5ab5a5174aa2f4df2dc20` |

Choose Electron + React for the first desktop distribution. This gives consistent rendering for device views, JSON editing and evidence reports, and packages the Node execution runtime. Tauri's system WebView can reduce shell size, but does not eliminate the need to distribute this product's Node runtime. SwiftUI is viable for a separately implemented Mac-native interface, but is not required for mobile automation quality.

## Boundaries

- React renderer: no Node access, no device commands, no model credentials.
- Local service: project configuration, source intake, model calls, immutable scenarios, run contracts and evidence.
- Device driver: exclusive device ownership, observations, guarded actions and capture.
- Go network worker: proxy transport, schema registry, PB, explicit mock activation and hit records.
- Internal adapters: company schema and protocol specifics. No dependency on a full Goblin/Bmitm installation.
- CLI/MCP: clients of the same services; optional for humans.

UI and network administrative interfaces bind to loopback, authenticate operations, reject unrelated browser origins and do not automatically change system trust. Network interception setup is explicit and separate from observing and operating the app.

Independent web deployment, shared remote workers and other-platform certification remain subsequent acceptance work. AndroidWorld >=99.1% and comparable Artemis performance are release requirements, not established results.
