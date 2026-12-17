import {op, OpError} from "./operation.js";
import {parseJSON} from "./json.js";
import {csv} from "./csv.js";
import type {ResourceContent} from "./generated/protocol.js";

export type {ResourceContent} from "./generated/protocol.js";

/** Bytes of one versioned data resource file frozen into this run's bindings.
 * The Engine resolves the binding's locked revision, so a replayed run reads
 * the same content it originally executed against. */
export interface ResourceData {
  bytes: (input: string, path: string) => Promise<Buffer>;
  text: (input: string, path: string) => Promise<string>;
  csv: (input: string, path: string) => Promise<Record<string, string>[]>;
  json: <T>(input: string, path: string) => Promise<T>;
}

function validateResourceContent(result: unknown): ResourceContent {
  const value = result as ResourceContent;
  if (!value || typeof value !== "object" ||
      typeof value.source !== "string" || !value.source ||
      typeof value.revision !== "string" || !value.revision ||
      typeof value.path !== "string" || !value.path ||
      typeof value.body !== "string" ||
      !/^(?:[A-Za-z0-9+/]{4})*(?:[A-Za-z0-9+/]{2}==|[A-Za-z0-9+/]{3}=)?$/.test(value.body) ||
      Buffer.from(value.body, "base64").toString("base64") !== value.body)
    throw new OpError("RESOURCE_READ_RESULT_INVALID", result);
  return value;
}

async function readResource(input: string, path: string): Promise<Buffer> {
  if (!input || !path) throw new OpError("RESOURCE_READ_INPUT_REQUIRED", { input, path });
  const content = validateResourceContent(
    await op<unknown>("resource.read", { input, path }),
  );
  return Buffer.from(content.body, "base64");
}

export function createResourceData(): ResourceData {
  return {
    bytes: (input, path) => readResource(input, path),
    text: async (input, path) => (await readResource(input, path)).toString("utf8"),
    csv: async (input, path) => csv((await readResource(input, path)).toString("utf8")),
    json: async <T>(input: string, path: string) => parseJSON((await readResource(input, path)).toString("utf8")) as T,
  };
}
