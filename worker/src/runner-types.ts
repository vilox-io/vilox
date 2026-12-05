import type { TestOptions } from "./index.js";
export interface ManifestTest {
  testId: string;
  title: string;
  file: string;
  options: TestOptions;
  row?: Record<string, string>;
}
export interface Snapshot {
  version: string;
  protocolVersion: string;
  bundle: string;
  manifest: ManifestTest[];
  config: Record<string, unknown>;
  sourceGraph: Record<string, string>;
  sourceFiles?: Record<string, string>;
}
