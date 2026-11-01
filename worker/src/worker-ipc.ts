import {UnsafeJSONInteger} from "./json.js";
import {DefinitionMismatchError,CollectionValidationError} from "./author-error.js";
import { createReadStream, writeSync } from "node:fs";
import { parseJSON } from "./json.js";

const maxFrame = 64 << 20;

export function writeFrame(value: unknown): void {
  const body = Buffer.from(JSON.stringify(value));
  if (!body.length || body.length > maxFrame) throw new Error("WORKER_INVALID_FRAME");
  const header = Buffer.alloc(4);
  header.writeUInt32BE(body.length);
  const frame = Buffer.concat([header, body]);
  for (let offset = 0; offset < frame.length;)
    offset += writeSync(4, frame, offset, frame.length - offset);
}

export async function* readFrames(): AsyncGenerator<Record<string, unknown>> {
  const input = createReadStream("", { fd: 3, autoClose: false });
  let buffered = Buffer.alloc(0);
  for await (const chunk of input) {
    buffered = Buffer.concat([buffered, chunk]);
    while (buffered.length >= 4) {
      const length = buffered.readUInt32BE(0);
      if (!length || length > maxFrame) throw new Error("WORKER_INVALID_FRAME");
      if (buffered.length < 4 + length) break;
      const frame = parseJSON(buffered.subarray(4, 4 + length).toString("utf8"));
      if (!frame || typeof frame !== "object" || Array.isArray(frame)) throw new Error("WORKER_INVALID_FRAME");
      buffered = buffered.subarray(4 + length);
      yield frame as Record<string, unknown>;
    }
  }
  if (buffered.length) throw new Error("WORKER_INVALID_FRAME");
}

export function publicWorkerError(error: unknown, collection = false): string {
  if (error instanceof DefinitionMismatchError) return "DEFINITION_MISMATCH";
  if (collection && error instanceof CollectionValidationError) return error.code;
  if (collection && error instanceof UnsafeJSONInteger) return "UNSAFE_JSON_INTEGER";
  return "WORKER_FAILED";
}
