# Benchmarks

`npm run benchmark:locator` measures Locator selection and codegen over a
deterministic 10,000-node normalized tree. It reports local throughput and does
not impose a timing gate on shared CI hardware. Device observation latency is
measured separately from real run events because native tree collection and
host-side Locator evaluation have different performance boundaries.

`benchmark:device` measures one explicitly selected App build on connected
targets. It reports each platform separately: cold session/App start, hot
tree+screenshot observations, native timing breakdown, element count and close
evidence. The first observation is a warm-up and is excluded.

```sh
npm run benchmark:device -- \
  --target android=emulator-5560 \
  --target ios=C341D1E4-D9A3-4336-BBF0-891F2AE0D3F4 \
  --target harmony=127.0.0.1:5555 \
  --app-id dev.vela.demo --rounds 10 --output vela-device-benchmark.json
```

Use the configured DevEco HDC through `VELA_HDC_PATH` or `--hdc-path`. Do not
compare numbers from different App builds, host hardware, device/OS versions,
capture options or warm-up rules. This measures Device observation, not model
task success.
