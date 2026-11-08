# Independent Hub delivery

Hub is an explicitly selected component. Its version comes from the existing
product `.codex-plugin/plugin.json`; there is no second version file. Source
identity uses the existing repository `scripts/source-manifest.py`, which
already includes `contracts/hub.schema.json`, Hub Go sources and packaging.

Build only Hub, using the already installed Go toolchain and cached modules:

```sh
python3 packaging/hub.py build --output /absolute/new/hub-candidate --target host
```

Or select Hub during a normal complete plugin build:

```sh
python3 packaging/plugin.py build --output /absolute/new/product-candidate --include-hub --unsigned
```

The standalone payload is `hub-candidate/hub/`; the complete build places the
same independent payload at `product-candidate/components/hub/`. There is one
canonical Hub payload per build. It is outside `plugin/runtime`, is not
registered as an MCP/CLI alias, and is not installed by plugin installation.
Omitting `--include-hub` does not produce Hub. No build command starts a Hub
listener, replaces a shared runtime, changes product versions or installs a
background service. The binary's only entry is `bin/vilox-hub`, with `version`,
`serve`, `agent`, and `rpc` subcommands.

The build snapshots only actual main-module Go source/embed inputs from the
selected Hub dependency closure into a temporary directory and removes it
after compilation. It never copies a second large build tree into the
deliverable. Only the Hub, public Engine RPC client, generated public contracts and shared digest helper
are accepted as local dependencies; business extensions, device payloads,
workers and Node are not part of this component. Third-party dependencies and
their observed local license texts come from the actual locked Go graph. Go
runs with `GOTOOLCHAIN=local`, module proxy/sum downloads disabled and
`-mod=readonly`; a missing toolchain/module fails instead of downloading it.

An explicit `--target darwin/arm64`, `darwin/amd64`, `linux/arm64` or
`linux/amd64` requests a cross-build using the same installed compiler. The
receipt records actual Go build metadata and target. A foreign target is not
executed, and cannot receive a passing local runtime smoke receipt. Build
success alone does not qualify every advertised target for production.

Each payload includes `release-manifest.json`, the original complete source
inventory, the standalone Hub schema, operation instructions, LICENSE/NOTICE
and the actual Go component/license inventory. The manifest and build receipt
identify the source tree, product version, build ID, schema hash, target and
every payload file's size/hash. On the host target, verification also reads the
compiled version/source/schema/build identity from the actual binary. Any
source change during packaging produces `source_changed_rebuild_required` and
a failed command; that candidate is not the current source deliverable.

Verify material without starting a service:

```sh
python3 packaging/hub.py verify --component /absolute/new/hub-candidate/hub
```

Explicitly request the isolated local HTTP smoke test:

```sh
python3 packaging/hub.py verify --component /absolute/new/hub-candidate/hub --smoke
```

Verification hashes and validates the complete payload before running its
declared executable. Smoke uses a new private temporary state root, an ephemeral
random owner credential and `127.0.0.1:0`. It checks an original team-creation
request, exact idempotent response, and original receipt readback. It sends
SIGINT only to its own child and requires a clean exit before returning a
passing receipt. It never calls a local Engine, a device, or external
notifications. It bypasses ambient HTTP proxies for its loopback request.

To operate Hub, explicitly run `bin/vilox-hub serve --config /private/serve.json`
or `agent --config /private/agent.json --state-root /private/producer`, following
the included README. No credential or deployable server configuration is
bundled. The schema path in that explicit configuration must select the
packaged `contracts/hub.schema.json` verified by this receipt.

The release metadata deliberately reports `installed=false`,
`backgroundServiceStarted=false`, `productionSigned=false`, and
`notarized=false`. Signing remains pending explicit credentials and
authorization. These development artifacts do not prove public deployment,
TLS/certificate operations, signing/notarization, external WeCom delivery,
real paired-device acceptance or automatic full Trace ZIP transfer. The
technical license inventory is not legal redistribution clearance.
