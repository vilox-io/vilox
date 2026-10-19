# Source report corrections and evidence limits

These notes govern final integration; raw worker reports remain unchanged.

- A2 AD8 request-execution-locks.ts citation must end at L100, not L101. A2 AB6 ArbigentAgent.kt must end at L1554, not L1555. Both actual file hashes match pinned receipts.
- A32: Artemis release/inconclusive handling is not a final all-tests-pass signal. Parent B39 traces compute_test_summary / compute_run_outcome and confirms failed/inconclusive/unchecked checks remain separate from task_status completed.
- A34: deltaEvidenced is an implementation predicate/heuristic, not proof of causality against asynchronous or unmanaged actions, and not a replacement for required business obligations.
- A29 and parent B05/B15 supersede A01/A05/A06 broad negatives: daemon request locks, WDA generation handling and Argent command status exist with their documented scopes and limits. No generic cross-host exclusion/exactly-once follows.
- C01 raw report is truncated in C05 after97lines despite normal end_turn. The project coverage table exists but detailed C05–C28 cannot be treated as delivered until the C2 continuation is reviewed.
- License descriptions are source notices and dependency-policy inputs, not complete legal/transitive clearance. GPL is not categorically a ban on embedding. FSL/internal-use/custom binary terms must not silently become required distributable dependencies. Missing root license does not prove no authorization exists anywhere.
- Preinstalled signed XCTest Runner startup may avoid xcodebuild during launch; first-time build/sign/install/trust and OS/host feasibility remain prerequisites. Source branches mentioning OS versions do not verify actual released-version behavior.
- Public client/protocol/API declarations and opaque cloud/native services are explicitly distinguished. Inspection of wrappers cannot prove absent downstream ownership, nor prove server reliability.
- All research here is selected static-source inspection. No upstream code/build/benchmark/model evaluation/phone action was run. Repository counts and hashes demonstrate research scope/integrity, not product correctness or device acceptance.
- C2 C28: STF group.ts is a Node/ZeroMQ plugin in the host device-worker, not a phone-resident agent. Its ownership events do not prove handset-native fencing/termination; see parent-review-C.md.
- C2 recommendations are not guarantees: full gesture command is not atomic rollback, stable IDs alone are not durable exactly-once, and process/port disappearance is not full OS queue closure. Unknown mutation is fenced irrespective of screenshot freshness.
- Source C/C2 has now been read in full by the parent and accepted only as bounded, corrected research input; the new product plan still requires separate final review.
- Parent native-completion note: WDA FBXCTestDaemonsProxy.m:106–131 awaits an eventSynthesizer completion through FBRunLoopSpinner class method25–34 (no local timeout). Generic W3C OK on top is not evidence that the underlying primitive has only a transport ACK. New narrow protocol may reuse/test it; this still does not prove durable input identity, business success or kill-based queue quiescence. See PARENT-NATIVE-COMPLETION-NOTE.md.
