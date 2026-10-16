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
  --app-id dev.vilox.demo --rounds 10 --output vilox-device-benchmark.json
```

Set `HDC_HOME` to the DevEco `openharmony/toolchains` directory and add it to
`PATH` when invoking `hdc` directly. Do not
compare numbers from different App builds, host hardware, device/OS versions,
capture options or warm-up rules. This measures Device observation, not model
task success.

`benchmark:timeline` measures the device-evidence portion of `agent.watch` with
the same owned Driver lifecycle used by a run. It reports the declared source
mode, requested and actual window duration, selected/unique frame counts,
frame intervals, observed frame rate, bytes and cleanup evidence. It does not
call an insight model and therefore does not report model accuracy or cost.

```sh
npm run benchmark:timeline -- \
  --target android=emulator-5560 \
  --target ios=C341D1E4-D9A3-4336-BBF0-891F2AE0D3F4 \
  --target harmony=127.0.0.1:5555 \
  --app-id dev.vilox.demo --rounds 5 --duration 2500 --interval 500 --frames 6 \
  --output vilox-timeline-benchmark.json
```

Snapshot sources may finish their final admitted native capture after the
requested duration. The report preserves the actual timestamps instead of
claiming the configured cadence was achieved.
Harmony selects the installed signed TestKit Helper only when
`VILOX_HARMONY_SCREEN_RUNNER` names its verified manifest; otherwise it declares
the official UiTest snapshot source. Compare the reported source and mode as
well as observed cadence. A continuous PNG producer does not guarantee a video
frame rate. Setup and device evidence are recorded in Device README and
DEVELOPMENT.md.
The frame cap spreads samples across the requested duration, including a fresh
final frame. Results from the earlier implementation, which stopped at the cap,
do not measure an equivalent observation window.

`benchmark:replay` is a deterministic engine benchmark for Agent trace reuse.
It records one semantic trace, proves a strict replay dispatches the same
guarded action with zero model calls, then changes the starting observation and
the environment identity independently. The benchmark requires explicit
`start_observation_changed` and `environment_changed` miss reasons before
fallback. It uses a scripted local actor, so it measures replay and invalidation
contracts rather than model quality.

```sh
npm run benchmark:replay -- --output vilox-replay-benchmark.json
```

The benchmark also supplies an App identity with version metadata but no
verified content identity. Fallback execution calls the actor again; strict
replay must reject with zero model calls and zero actions. This prevents a
version string or one launcher executable hash from authorizing reuse of an
unverified installed bundle.
