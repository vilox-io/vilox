import {asset} from "./author.js";
import {runtime} from "./runtime.js";
import {parseJSON} from "./json.js";
import {Locator,type NativeActionOptions} from "./locator.js";
import type {TestContext} from "./context.js";
import type {AILockFile,AILockEntry} from "./generated/protocol.js";
import type {ValidateFunction} from "ajv";

export class AILockError extends Error {
  constructor(readonly code: string) { super(code); this.name = "AILockError"; }
}
let validator: Promise<ValidateFunction<AILockFile>> | undefined;
export async function readAILock(bytes: Uint8Array): Promise<AILockFile> {
  const validate = await (validator ??= Promise.all([import("ajv/dist/2020.js"), import("./generated/schema.json", {with:{type:"json"}})]).then(([{Ajv2020},{default:schema}]) => {
    const ajv = new Ajv2020({strict:false,validateFormats:false});
    ajv.addSchema(schema);
    return ajv.compile<AILockFile>({$ref:schema.$id+"#/$defs/AILockFile"});
  }));
  const value: unknown = parseJSON(Buffer.from(bytes).toString("utf8"));
  if (!validate(value)) throw new AILockError("AI_LOCK_INVALID");
  const seen = new Set<string>();
  const captureLocal = (item: unknown): boolean => !!item && typeof item === "object" &&
    (Object.hasOwn(item,"nodeId") || Object.values(item).some(captureLocal));
  for (const entry of value.entries) {
    const key = JSON.stringify([entry.description,entry.action,entry.platform,entry.app]);
    if (seen.has(key)) throw new AILockError("AI_LOCK_DUPLICATE_ENTRY");
    if (captureLocal(entry.selector)) throw new AILockError("AI_LOCK_CAPTURE_REFERENCE_FORBIDDEN");
    if (!Number.isFinite(Date.parse(entry.reviewedAt))) throw new AILockError("AI_LOCK_REVIEW_REQUIRED");
    seen.add(key);
  }
  return value;
}
export interface LockedAI {
  tap(description: string, options?: NativeActionOptions): Promise<unknown>;
  type(description: string, text: string, options?: NativeActionOptions & {replace?: boolean}): Promise<unknown>;
}
export function createLockedAI(context: TestContext): LockedAI {
  let lock: Promise<AILockFile> | undefined;
  const resolve = async (description: string, action: AILockEntry["action"], app?: string): Promise<AILockEntry> => {
    const r = runtime();
    if (typeof description !== "string" || !description.trim()) throw new AILockError("AI_DESCRIPTION_REQUIRED");
    const config = r.projectConfig?.ai as {lock?:unknown} | undefined;
    if (!config || typeof config.lock !== "string" || !config.lock) throw new AILockError("AI_LOCK_REQUIRED");
    if (!["android","ios","harmony"].includes(r.platform ?? "")) throw new AILockError("AI_LOCK_DEVICE_PLATFORM_REQUIRED");
    const file = await (lock ??= readAILock(asset(config.lock)));
    const entries = file.entries.filter(entry => entry.description === description && entry.action === action && entry.platform === r.platform && (app === undefined || entry.app === app));
    if (entries.length === 0) throw new AILockError("AI_LOCK_ENTRY_MISSING");
    if (entries.length !== 1) throw new AILockError("AI_LOCK_APP_REQUIRED");
    return entries[0];
  };
  return {
    tap: (description, options = {}) => contextOperation(async () => {
      const entry = await resolve(description,"tap",options.app);
      return new Locator(context,entry.selector).tap({...options,app:entry.app});
    }),
    type: (description, text, options = {}) => contextOperation(async () => {
      const entry = await resolve(description,"type",options.app);
      return new Locator(context,entry.selector).type(text,{...options,app:entry.app});
    }),
  };
}
// Track parsing and lookup errors too, including an unawaited missing lock.
import {ownOperation as contextOperation} from "./operation.js";
