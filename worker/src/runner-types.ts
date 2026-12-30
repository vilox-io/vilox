import type { ReplayInputs } from "./replay-inputs.js";
import type { CaseVisualCheck } from "./generated/protocol.js";
import type { TestOptions } from "./index.js";
export interface ManifestTest {
  capabilities?: import("./generated/protocol.js").CapabilityRequirement[];
  testId: string;
  title: string;
  file: string;
  options: TestOptions;
  row?: Record<string, string>;
  visualChecks?: CaseVisualCheck[];
}
export interface Snapshot {
  bundle: string;
  manifest: ManifestTest[];
  config: Record<string, unknown>;
  inputRefs?: string[];
  replayInputs?: Record<string, ReplayInputs>;
}
