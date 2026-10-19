# Parent supporting source review

Fixed-SHA selected call chains only; no upstream execution/build/benchmark/device validation.

## B27 — Compile an explicit, closed schema graph before execution

Observed: Protocompile exposes a resolver and parse/link/descriptor pipeline with bounded parallelism, context cancellation and errors. SourceResolver permits ambient filesystem/CWD access unless the caller supplies controlled import paths/accessors.

Limits: A compiler API is not a network fixture admission policy. It does not pin the caller's sources, approve imports or bind a compiled schema to traffic.

New design implication: The new product should freeze the complete imported source graph, compiler options and artifact hashes; reject missing/ambiguous imports before reserving a device. Never resolve a test against a mutable ambient working directory.

- [bufbuild/protocompile · compiler.go:45–127](https://github.com/bufbuild/protocompile/blob/b72c9bfe262382c6e1153171e5908b70bc2f279f/compiler.go#L45-L127) · SHA256 `ca61a78e2eccb41937f7e0a8fc2cd5954f2688abbb0dfdc084ece108f41cc551`
- [bufbuild/protocompile · compiler.go:150–220](https://github.com/bufbuild/protocompile/blob/b72c9bfe262382c6e1153171e5908b70bc2f279f/compiler.go#L150-L220) · SHA256 `ca61a78e2eccb41937f7e0a8fc2cd5954f2688abbb0dfdc084ece108f41cc551`
- [bufbuild/protocompile · resolver.go:116–161](https://github.com/bufbuild/protocompile/blob/b72c9bfe262382c6e1153171e5908b70bc2f279f/resolver.go#L116-L161) · SHA256 `01d4065993343d9e5c6f920bc3375cac22d5fbc98895c474019acfcdfdb408a0`

## B28 — Descriptor-based RPC admission and live reflection are different authorities

Observed: Grpcurl can construct descriptor sources from sets or proto files, resolves imports and methods, and creates requests from the selected schema; InvokeRPC uses the supplied context and documents concurrent bidirectional request-supplier requirements.

Limits: Interactive reflection is useful for exploration but cannot alone identify an immutable test schema. This source does not establish target-App traffic attribution.

New design implication: Offer exploration from live reflection as a draft; a test execution must select a frozen descriptor artifact, exact method and message policy. Retain explicit streaming and cancellation semantics.

- [fullstorydev/grpcurl · desc_source.go:35–125](https://github.com/fullstorydev/grpcurl/blob/1bac0f73832fa58af6af5c4c19a581886e1fe7a0/desc_source.go#L35-L125) · SHA256 `e583b7af672593228f601a8566dfc6cc65960339aba3ef74269abbaf2996c2d6`
- [fullstorydev/grpcurl · invoke.go:75–128](https://github.com/fullstorydev/grpcurl/blob/1bac0f73832fa58af6af5c4c19a581886e1fe7a0/invoke.go#L75-L128) · SHA256 `3e7d7f87499fe5c877db2016a92a312c2edc1615d28dabbbc9cf2e2c06f7e186`

## B29 — Proxy streams have independent direction, cancellation and half-close states

Observed: Grpc-proxy resolves the full method, inherits context, forwards headers/trailers and pumps two streams; EOF, CloseSend and error cancellation are handled separately.

Limits: A transport stream ending does not prove complete retained message evidence or a business assertion. This is a forwarding mechanism, not an identified-device protocol.

New design implication: Represent direction, message sequence, half-close, deadline, error and evidence truncation explicitly. Do not turn Flow.Done or a TCP close into a complete business-evidence flag.

- [mwitkow/grpc-proxy · proxy/handler.go:34–149](https://github.com/mwitkow/grpc-proxy/blob/2866842de9a5e5e7c4916394e68b30fab0b0c282/proxy/handler.go#L34-L149) · SHA256 `8510984f0600d543a8accfe19e92e6c4b3416a5f6fd6bdb4258d2180f134899f`

## B30 — Protobuf editing must preserve presence, oneof and unknown-wire information

Observed: Dynamicpb checks field descriptors/types and clears the other oneof member on assignment. The decoder retains unknown field bytes unless DiscardUnknown is selected.

Limits: A generic JSON view loses wire-level information unless the new editor deliberately preserves it. These files do not implement compression or every gRPC framing mode.

New design implication: Use descriptor-aware typed patches on retained original wire messages, declare unsupported framing/compression, and persist schema/patch hashes. A JSON preview is not the lossless source of truth.

- [protocolbuffers/protobuf-go · types/dynamicpb/dynamic.go:217–249](https://github.com/protocolbuffers/protobuf-go/blob/e9ee2a76ab8eef359299e31736cf5cbdbd4d7048/types/dynamicpb/dynamic.go#L217-L249) · SHA256 `7029df2e6491afa77c8204a69e16f2b3e64547133506f0c31631362d42af9380`
- [protocolbuffers/protobuf-go · types/dynamicpb/dynamic.go:312–342](https://github.com/protocolbuffers/protobuf-go/blob/e9ee2a76ab8eef359299e31736cf5cbdbd4d7048/types/dynamicpb/dynamic.go#L312-L342) · SHA256 `7029df2e6491afa77c8204a69e16f2b3e64547133506f0c31631362d42af9380`
- [protocolbuffers/protobuf-go · proto/decode.go:190–221](https://github.com/protocolbuffers/protobuf-go/blob/e9ee2a76ab8eef359299e31736cf5cbdbd4d7048/proto/decode.go#L190-L221) · SHA256 `5259b0da78b384fcce573d774277f13e83a1f06b7fd212dd5f6fc617b3941917`

## B31 — Stub-only and generated-response modes need explicit, distinct contracts

Observed: Fauxrpc dispatches a matched route, parses and validates bounded requests, tries a configured stub, and can generate a response when stubs are not mandatory. Its single-file registry loader logs unsupported extensions and returns nil.

Limits: Generated data can be useful during exploration; it is not evidence that an intended business Mock matched. A successful loader return alone does not prove every requested schema was admitted.

New design implication: For asserted tests, compile exact rules and schema types before running. Reject unsupported entries and missing required matches. Make synthetic generation a separately selected exploration mode, never a silent success fallback.

- [sudorandom/fauxrpc · private/engine/dispatcher.go:30–180](https://github.com/sudorandom/fauxrpc/blob/8e5367077b1db46e922bbd95510da5ceced14a0b/private/engine/dispatcher.go#L30-L180) · SHA256 `ec1e2b28e3b1cde1923d32e77f1fc0def01baac2b89daf93056a661feeb59be7`
- [sudorandom/fauxrpc · private/registry/loader_single_file.go:1–25](https://github.com/sudorandom/fauxrpc/blob/8e5367077b1db46e922bbd95510da5ceced14a0b/private/registry/loader_single_file.go#L1-L25) · SHA256 `a23da321fc0c4f6e620a4c17c00ba6aaac5cd6a294724394b84fcd3dddda8871`

## B32 — Transport defaults must not silently inherit the user machine's proxy or trust policy

Observed: Goproxy NewProxyHttpServer configures ProxyFromEnvironment and an InsecureSkipVerify TLS transport. Filters can produce canned responses and HTTPS CONNECT handling is independent.

Limits: The inspected defaults are upstream behavior, not a recommendation. The source does not prove the policies of every downstream integrator.

New design implication: The new product must select outbound routes explicitly, verify upstream TLS by default, and keep its interception CA separate from outbound trust. In this research and plan, do not chain into or mutate live proxy8899.

- [elazarl/goproxy · proxy.go:44–104](https://github.com/elazarl/goproxy/blob/a05e9220be0b6fd84566bf0d5f5880be94f3db36/proxy.go#L44-L104) · SHA256 `65cbbe3a2e0ac2db62e1c80f95d8c31462f0094ef34620b324bb24a450ad1c73`
- [elazarl/goproxy · proxy.go:167–181](https://github.com/elazarl/goproxy/blob/a05e9220be0b6fd84566bf0d5f5880be94f3db36/proxy.go#L167-L181) · SHA256 `65cbbe3a2e0ac2db62e1c80f95d8c31462f0094ef34620b324bb24a450ad1c73`
- [elazarl/goproxy · https.go:140–178](https://github.com/elazarl/goproxy/blob/a05e9220be0b6fd84566bf0d5f5880be94f3db36/https.go#L140-L178) · SHA256 `c12ff3b040cb659d5400f8e1ec663f3d1323cf89a0a73b6746110cbdbd858829`

## B33 — Visual comparators, semantic review and baseline approval are distinct decisions

Observed: The actual VRT backend selects a comparator, runs a diff worker pool and falls back to pixelmatch for an unknown comparator enum. Its VLM path begins with a pixel result and may change status; missing inputs/errors retain the pixel result. Test-run creation copies baseline images; explicit approval updates the accepted status, while matching variations produce suggestions.

Limits: This supplements B26: the separate backend implementation is now inspected; the deployment-only top-level snapshot remains insufficient by itself. No VRT runtime or model result was executed.

New design implication: Freeze comparator, dimensions, masks, thresholds and baseline identity in each obligation. Semantic review cannot silently replace a failed mandatory pixel check. New baseline acceptance is a separate authorized review action tied to exact bytes; old Vilox baseline import is out of scope.

- [Visual-Regression-Tracker/backend · src/compare/compare.service.ts:31–71](https://github.com/Visual-Regression-Tracker/backend/blob/73dc6af5fb3ff6abdd775a2955a8f7dbf0659b5e/src/compare/compare.service.ts#L31-L71) · SHA256 `ed0f2543f34e5b62680ee61ee18455690122aed0516e8c904e348aff9b5a253b`
- [Visual-Regression-Tracker/backend · src/compare/libs/vlm/vlm.service.ts:18–108](https://github.com/Visual-Regression-Tracker/backend/blob/73dc6af5fb3ff6abdd775a2955a8f7dbf0659b5e/src/compare/libs/vlm/vlm.service.ts#L18-L108) · SHA256 `c5c2a85e070c91a70be7e4a37228958e4f537272da7e08007ac0b7df1fbb352e`
- [Visual-Regression-Tracker/backend · src/test-runs/test-runs.service.ts:101–159](https://github.com/Visual-Regression-Tracker/backend/blob/73dc6af5fb3ff6abdd775a2955a8f7dbf0659b5e/src/test-runs/test-runs.service.ts#L101-L159) · SHA256 `06315becbbe7d75c28932d23b28be07cd7076a1d3eeaeca5ceaae95a6db7d7e9`
- [Visual-Regression-Tracker/backend · src/test-runs/test-runs.service.ts:270–294](https://github.com/Visual-Regression-Tracker/backend/blob/73dc6af5fb3ff6abdd775a2955a8f7dbf0659b5e/src/test-runs/test-runs.service.ts#L270-L294) · SHA256 `06315becbbe7d75c28932d23b28be07cd7076a1d3eeaeca5ceaae95a6db7d7e9`

## B34 — A perceptual image comparator must expose the exact comparison policy

Observed: Looks-same supports strict or CIEDE2000 comparison, optional caret/antialias exclusion and dimension handling. Defaults ignore caret/antialias; byte-identical inputs return equal before pixel comparison.

Limits: Perceptual tolerance is a visual criterion, not semantic business correctness. A wrapper must not call two captures equivalent without preserving capture identity and declared exclusions.

New design implication: Persist comparator/version, thresholds, masks/exclusions, dimensions, baseline and actual hashes. A skipped or unsupported visual check remains unverified rather than green.

- [gemini-testing/looks-same · index.js:22–92](https://github.com/gemini-testing/looks-same/blob/aa0be3758e68c4f7658cf609e3bf09b74e56884b/index.js#L22-L92) · SHA256 `e62c55a258df0710c13912102527043bceb787791c9478470b1cee415b7ef8c3`
- [gemini-testing/looks-same · index.js:165–228](https://github.com/gemini-testing/looks-same/blob/aa0be3758e68c4f7658cf609e3bf09b74e56884b/index.js#L165-L228) · SHA256 `e62c55a258df0710c13912102527043bceb787791c9478470b1cee415b7ef8c3`

## B35 — Comparison artifact publication is independent of baseline selection and acceptance

Observed: Reg-suit runs expected-key resolution, expected fetch, comparison, actual-key creation, publish and notify as separate steps. Expected-key failures become null; absent expected key/publisher skips fetch. Actual-key failure uses a timestamp fallback.

Limits: Those convenience fallbacks do not establish that the correct baseline was compared or approved. Source review did not exercise cloud publishing.

New design implication: New-system run artifacts and baselines have immutable content identities. Missing expected baseline must produce new-baseline/unverified status and an explicit review path, not successful regression acceptance. Publication/export does not change the verdict.

- [reg-viz/reg-suit · packages/reg-suit-core/src/processor.ts:70–95](https://github.com/reg-viz/reg-suit/blob/5c09c8eb1e356d7e8145e5850e6de17b2b25a5a0/packages/reg-suit-core/src/processor.ts#L70-L95) · SHA256 `76d3b853e1aabab3d42f8bd710fbc06066d2bbc48cfde75183f228624642ded9`
- [reg-viz/reg-suit · packages/reg-suit-core/src/processor.ts:98–146](https://github.com/reg-viz/reg-suit/blob/5c09c8eb1e356d7e8145e5850e6de17b2b25a5a0/packages/reg-suit-core/src/processor.ts#L98-L146) · SHA256 `76d3b853e1aabab3d42f8bd710fbc06066d2bbc48cfde75183f228624642ded9`
- [reg-viz/reg-suit · packages/reg-suit-core/src/processor.ts:150–220](https://github.com/reg-viz/reg-suit/blob/5c09c8eb1e356d7e8145e5850e6de17b2b25a5a0/packages/reg-suit-core/src/processor.ts#L150-L220) · SHA256 `76d3b853e1aabab3d42f8bd710fbc06066d2bbc48cfde75183f228624642ded9`

## B36 — Accessibility checks are a specialist evidence source with explicit not-run/suppressed states

Observed: ATF categorizes labeling, target size, contrast and accessibility implementation checks. Result types distinguish errors, warnings, information, resolved, not-run and suppressed; results may retain recyclable resources.

Limits: ATF is Android-specific and does not prove generic task/business success or iOS/Harmony accessibility conformance. The inspected model does not itself capture a consistent hierarchy/screenshot pair.

New design implication: Provide an optional capability-backed accessibility checker, with explicit severity/gate policy and resource cleanup. Preserve not-run/suppressed as such; never auto-map them to a passed business check.

- [google/Accessibility-Test-Framework-for-Android · src/main/java/com/google/android/apps/common/testing/accessibility/framework/AccessibilityCheck.java:20–53](https://github.com/google/Accessibility-Test-Framework-for-Android/blob/c65cab02b2a845c29c3da100d6adefd345a144e3/src/main/java/com/google/android/apps/common/testing/accessibility/framework/AccessibilityCheck.java#L20-L53) · SHA256 `f2bf34980ec68ab864703ad705e6db2d6ab0a7efc65fd7609e8f5bb8a5975505`
- [google/Accessibility-Test-Framework-for-Android · src/main/java/com/google/android/apps/common/testing/accessibility/framework/AccessibilityCheckResult.java:32–103](https://github.com/google/Accessibility-Test-Framework-for-Android/blob/c65cab02b2a845c29c3da100d6adefd345a144e3/src/main/java/com/google/android/apps/common/testing/accessibility/framework/AccessibilityCheckResult.java#L32-L103) · SHA256 `44a00be4be81b5339a9681a703570175e2efa9bdfc0246a32624aca0880a98bb`

## B37 — Property-based state-machine testing requires a resettable environment

Observed: Hypothesis constructs a fresh state-machine object per generated example, runs initialization/rules and checks invariants, then always calls teardown. Shrinking evaluates candidate choices through the engine and accepts smaller valid examples under a predicate.

Limits: Constructing a new Python object does not reset an external phone or business backend. Re-running/shrinking may repeat side effects, and model reproducibility does not prove a real-device replay is safe.

New design implication: Use property/fault testing for pure kernel state machines and fake providers first. Enable real-device sequence minimization only for declared resettable targets with proven setup/teardown and side-effect policy; never blindly shrink uncertain native input.

- [hypothesisworks/hypothesis · hypothesis/src/hypothesis/stateful.py:121–181](https://github.com/hypothesisworks/hypothesis/blob/718686d1e392968eb0953c043ef249c5d9d11a59/hypothesis/src/hypothesis/stateful.py#L121-L181) · SHA256 `a4f3ebaf277dbda65f1ee0f7c2644d542c36eedbf59ca74aa1c365ede570e1f4`
- [hypothesisworks/hypothesis · hypothesis/src/hypothesis/stateful.py:209–238](https://github.com/hypothesisworks/hypothesis/blob/718686d1e392968eb0953c043ef249c5d9d11a59/hypothesis/src/hypothesis/stateful.py#L209-L238) · SHA256 `a4f3ebaf277dbda65f1ee0f7c2644d542c36eedbf59ca74aa1c365ede570e1f4`
- [hypothesisworks/hypothesis · hypothesis/src/hypothesis/internal/conjecture/shrinker.py:394–450](https://github.com/hypothesisworks/hypothesis/blob/718686d1e392968eb0953c043ef249c5d9d11a59/hypothesis/src/hypothesis/internal/conjecture/shrinker.py#L394-L450) · SHA256 `269e3aa866047cf1fa26cd65032c8178596beb3d7d4b67c11d1c51628fc1905c`

## B38 — External stream processing exposes explicit fail-open/fail-closed policy

Observed: Envoy ext_proc separately tracks streamed buffers/watermarks and per-call timers. gRPC errors and message timeouts take configured fail-open or immediate error paths; a fail-open timeout ignores further external processing for that request.

Limits: Stream timeout policy does not cancel already performed external side effects or establish complete captured evidence. No full Envoy deployment/footprint benchmark was performed.

New design implication: A new network plane should define failure policy per observation/Mock obligation, retain streaming/backpressure and truncation states, and choose dependency footprint intentionally. Do not silently fail open on a mandatory Mock/evidence requirement.

- [envoyproxy/envoy · source/extensions/filters/http/ext_proc/processor_state.cc:90–130](https://github.com/envoyproxy/envoy/blob/45f1e1008400c0fc790d8c50d37905114bb63cac/source/extensions/filters/http/ext_proc/processor_state.cc#L90-L130) · SHA256 `62787e334b3fbcb1386310f5fc16bd960f66f8691e3a8c434169bb30c06063f0`
- [envoyproxy/envoy · source/extensions/filters/http/ext_proc/ext_proc.cc:2102–2179](https://github.com/envoyproxy/envoy/blob/45f1e1008400c0fc790d8c50d37905114bb63cac/source/extensions/filters/http/ext_proc/ext_proc.cc#L2102-L2179) · SHA256 `e130b8a442dd62c065dae1ef749300e612db4e2ac24ae35bba8512f4c8afff50`

## B39 — Artemis release, task completion and check results are separately represented

Observed: Compute_test_summary folds declared and recorded check items into passed/failed/inconclusive/unchecked, retaining retired items. Compute_run_outcome independently sets task_status completed/partial/blocked; failed asserts do not alter task_status but remain tests.failed.

Limits: This corrects any reading of A32 that treats permissive release/inconclusive handling as an automatic final all-tests-passed report. No generic overall green verdict is proven by the release function alone.

New design implication: Keep job lifecycle, business-check result, operation certainty and cleanup dimensions separate, then derive the product's advertised green state from an explicit required-obligation policy. Ending or releasing a job must never rewrite historical check results.

- [google/artemis · artemis/graph/checkpoints.py:1139–1218](https://github.com/google/artemis/blob/351ca8422f7b5b54e80a9c1ce03a222e02415b6b/artemis/graph/checkpoints.py#L1139-L1218) · SHA256 `491fd656de8a28bdc8dd83da0c2f6b3c7c28a1d6ea075edbb254a9d7747fdfda`

## B40 — Fixture cancellation and native operation settlement need separate owners

Observed: E2e extended fixtures bind to one attempt, expose each value once, reverse completed setups for teardown, and handle setup that reaches use after abandonment by releasing it into detached teardown. Standalone-attempt close aborts the attempt, waits abandoned steps with a cleanup deadline, asks the executor to settle when the worker is not interrupted, closes the native session and persists cleanup separately.

Limits: An abort signal and detached JavaScript teardown cannot by themselves prove external native work stopped. The inspected worker/host path delegates native certainty to the executor/provider; no generic physical exactly-once guarantee follows from fixture cleanup.

New design implication: New author-language worker lifetime and per-attempt fixture semantics should be explicit. The resource authority must outlive a dead/unresponsive worker and retain pending native ownership. A fresh process does not reset the App, backend or network. Trace retries only after required closure/reset evidence, not merely after JS promise disposal.

- [tester-army/e2e · packages/e2e/src/run/extended-fixtures.ts:49–164](https://github.com/tester-army/e2e/blob/ef977f4856da009cac26d78d2e9bb14e5991ee41/packages/e2e/src/run/extended-fixtures.ts#L49-L164) · SHA256 `69665faccf2cc53464ab479ab02ec7d7b1edaa01f2ba61900b706856f8a0357c`
- [tester-army/e2e · packages/e2e/src/run/standalone-attempt.ts:155–244](https://github.com/tester-army/e2e/blob/ef977f4856da009cac26d78d2e9bb14e5991ee41/packages/e2e/src/run/standalone-attempt.ts#L155-L244) · SHA256 `1de3c1345a208fd62c19268c77f619b424b7b1679f67f19e432b5985e9e32908`
