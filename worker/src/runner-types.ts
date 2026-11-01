import type {StaticAuthorTest} from "./author-analysis.js";
import type { TestOptions, Asset } from "./index.js";
export interface ManifestTest {
  testId: string;
  title: string;
  file: string;
  lineHash: string;
  hash: string;
  options: TestOptions;
  row?: Record<string, string>;
}
export interface Snapshot {
  version: string;
  protocolVersion: string;
  bundle: string;
  bundleHash: string;
  manifest: ManifestTest[];
  assets: Record<string, Asset>;
  config: Record<string, unknown>;
  sourceGraph: Record<string, string>;
  sourceFiles?: Record<string, string>;
  authorAnalysis: {sourceGraphHash:string;dependencyProof:string;tests:Array<Partial<StaticAuthorTest>&{testId:string;hash:string}>};
  hash: string;
}
