#!/usr/bin/env node
import { pathToFileURL } from "node:url";
import { collect, projectWebviewPort } from "./runner-collect.js";
import { attempt } from "./runner-attempt.js";
import { runLane } from "./worker-lane.js";
import {AuthorRuntimeError,authorErrorEnvelope} from "./author-error.js";
import { publicWorkerError, writeFrame } from "./worker-ipc.js";
export { collect } from "./runner-collect.js";

async function main() {
  const [mode, input, output, workspaceRoot] = process.argv.slice(2);
  if (mode === "lane") return runLane();
  const abort = new AbortController();
  process.on("SIGTERM", () => abort.abort());
  process.on("SIGINT", () => abort.abort());
  if (mode === "collect" && input && output) return collect(input, output, abort.signal);
  if (mode === "project-config" && input && output) return projectWebviewPort(input, output, abort.signal);
  if (mode === "attempt" && input && output && workspaceRoot) return attempt(input, workspaceRoot, output, abort.signal);
  if (mode === "outline" && input) {
    const { outlineFile } = await import("./outline.js");
    return outlineFile(input);
  }
  throw new Error("Usage: vilox-worker collect INPUT_JSON SNAPSHOT_JSON | project-config INPUT_JSON OUTPUT_PATH | attempt SNAPSHOT_JSON TEST_ID WORKSPACE_ROOT | outline FILE | lane");
}

// CLI output remains available to authors. Engine results always use the
// dedicated framed fd; logging author JSON cannot change the returned result.
function result(value: unknown) {
  if (process.env.VILOX_WORKER_IPC === "1") writeFrame(value);
  else console.log(JSON.stringify(value));
}
if (import.meta.url === pathToFileURL(process.argv[1] ?? "").href) {
  main().then(value => {
    if (value !== undefined) {
      result(value);
      if ((value as { status?: string }).status === "error") process.exitCode = 1;
    }
  }).catch(error => {
    const code = publicWorkerError(error instanceof AuthorRuntimeError ? error.cause : error, process.argv[2] === "collect" || process.argv[2] === "project-config");
    result(error instanceof AuthorRuntimeError ? { ...authorErrorEnvelope(error), error: code === "WORKER_FAILED" ? error.code : code } : { error: code });
    process.exitCode = 65;
  });
}
