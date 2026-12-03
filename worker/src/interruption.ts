import {randomUUID} from "node:crypto";
import {performance} from "node:perf_hooks";
import type {TestContext} from "./context.js";
import type {NativeOperationOutcome,Observation} from "./generated/protocol.js";
import {op,OpError,ownOperation} from "./operation.js";
import {runtime} from "./runtime.js";
import {appIdFor} from "./app-id.js";
import {immutableSelector,resolveNodes,type Selector,type SelectorCapture} from "./selector.js";

type AppInterruptionSource = { kind: "app"; app: string };
export type InterruptionSource = AppInterruptionSource | { kind: "system"; description: string };
export type InterruptionPolicy =
  | { kind: "wait-until-hidden" }
  | { kind: "tap-once"; target: Selector }
  | { kind: "observe-only" }
  | { kind: "manual"; instructions: string };
type AppInterruptionRequest = { id: string } & (
  | { source: AppInterruptionSource; blocker: Selector; blocking: true; policy: Extract<InterruptionPolicy,{kind:"wait-until-hidden"|"tap-once"}>; timeoutMs?: number }
  | { source: AppInterruptionSource; blocker: Selector; blocking: false; policy: Extract<InterruptionPolicy,{kind:"observe-only"}> }
);
export type InterruptionRequest = AppInterruptionRequest |
  { id: string; source: Extract<InterruptionSource,{kind:"system"}>; blocking: true; policy: Extract<InterruptionPolicy,{kind:"manual"}> };
function appInterruption(request: InterruptionRequest): request is AppInterruptionRequest {
  return request.source.kind === "app";
}
export interface InterruptionCapture {
  observationId: string;
  captureSeq: string;
  appContext: string;
  visibleMatches: number;
  evidenceRefs: string[];
}
export interface InterruptionResult {
  interruptionId: string;
  declarationId: string;
  source: InterruptionSource;
  blocking: boolean;
  policy: InterruptionPolicy["kind"];
  status: "processing" | "absent" | "not_blocking" | "handled" | "requires_manual";
  before?: InterruptionCapture;
  after?: InterruptionCapture;
  action?: NativeOperationOutcome;
  evidenceRefs: string[];
  manualInstructions?: string;
}

// This is an explicit authored operation, not a global input interceptor.
// Detection and disappearance use native facts; a failed read is never absence.
export function handleInterruption(context: TestContext, declaration: InterruptionRequest): Promise<InterruptionResult> {
  return ownOperation(async () => {
    const request = structuredClone(declaration);
    if (!request || typeof request !== "object" || !request.source || !["app","system"].includes(request.source.kind) ||
        !request.policy || typeof request.blocking !== "boolean")
      throw new OpError("INTERRUPTION_DECLARATION_INVALID",{});
    if (typeof request.id !== "string" || !request.id.trim()) throw new OpError("INTERRUPTION_ID_REQUIRED",{});
    const result: InterruptionResult = {
      interruptionId: randomUUID(), declarationId: request.id, source: request.source,
      blocking: request.blocking, policy: request.policy.kind, status: "processing", evidenceRefs: [],
    };
    const attach = async (phase: string) => {
      await context.testInfo.attach(`interruption-${request.id}-${result.interruptionId}-${phase}`,{
        contentType:"application/json", body:JSON.stringify({phase,declaration:request,result}),
      });
    };
    if (!appInterruption(request)) {
      if (request.policy.kind !== "manual" || typeof request.policy.instructions !== "string" || !request.policy.instructions.trim() ||
          typeof request.source.description !== "string" || !request.source.description.trim())
        throw new OpError("INTERRUPTION_MANUAL_INSTRUCTIONS_REQUIRED",{});
      // No system observation or control grant is implied by an App-scoped
      // attempt. Preserve the declaration as a request for human intervention.
      result.status = "requires_manual";
      result.manualInstructions = request.policy.instructions;
      await attach("requires-manual");
      throw new OpError("INTERRUPTION_REQUIRES_MANUAL",result,request.policy.instructions);
    }
    const app = request.source.app;
    const r = runtime();
    const snapshot = r.projectConfig?.workspaceSnapshot as {apps?:Record<string,string>;allowedApps?:Record<string,string[]>} | undefined;
    if (r.mode !== "attempt" || typeof app !== "string" || !app)
      throw new OpError("INTERRUPTION_APP_NOT_AUTHORIZED",{app});
    if (app !== appIdFor(snapshot?.apps, r.platform, r.runtimeKind) && !snapshot?.allowedApps?.[r.platform]?.includes(app))
      throw new OpError("INTERRUPTION_APP_NOT_AUTHORIZED",{app});
    if (!(request.blocking ? ["wait-until-hidden","tap-once"] : ["observe-only"]).includes(request.policy.kind))
      throw new OpError("INTERRUPTION_POLICY_INVALID",{});
    const timeoutMs = "timeoutMs" in request ? request.timeoutMs ?? context.timeouts.remainingMs() : context.timeouts.remainingMs();
    if (!Number.isSafeInteger(timeoutMs) || timeoutMs < 1) throw new OpError("INTERRUPTION_TIMEOUT_INVALID",{});
    const deadline = performance.now() + timeoutMs;
    const remaining = () => {
      const value = Math.floor(deadline-performance.now());
      if (value < 1) throw new OpError("INTERRUPTION_TIMEOUT",result);
      return value;
    };
    // The package constraint prevents an exposed system node from becoming
    // the declared App's blocker or dismissal target.
    const scoped = (selector: Selector): Selector => immutableSelector({kind:"and",locators:[selector,{package:app}]});
    const blocker = scoped({kind:"and",locators:[request.blocker,{visible:true}]});
    const capture = async (observation: Observation): Promise<InterruptionCapture> => {
      if (observation.appContext !== app)
        throw new OpError("INTERRUPTION_APP_CHANGED",{expectedApp:app,observedApp:observation.appContext,observationId:observation.obsId});
      const [nodes] = await resolveNodes(context.ui.resolve,observation as Observation & SelectorCapture,[blocker],context.signal);
      const evidenceRefs = [observation.treeRef,observation.screenshotRef].filter((ref):ref is string => typeof ref === "string" && ref.length>0);
      result.evidenceRefs = [...new Set([...result.evidenceRefs,...evidenceRefs])];
      return {observationId:observation.obsId,captureSeq:observation.captureSeq,appContext:observation.appContext,visibleMatches:nodes.length,evidenceRefs};
    };
    await attach("declared");
    result.before = await capture(await context.ui.observe({projection:"tree",signal:context.signal}) as Observation);
    await attach("detected");
    if (result.before.visibleMatches > 1) throw new OpError("LOCATOR_AMBIGUOUS",result);
    if (result.before.visibleMatches === 0) {
      result.status = "absent";
    } else if (!request.blocking) {
      result.status = "not_blocking";
    } else {
      if (request.policy.kind === "tap-once") {
        // Locator/action owns fresh target resolution and the single input
        // settlement. Unknown or failed input propagates; it is never replayed.
        result.action = await context.ui.locator(scoped(request.policy.target)).click({app,timeoutMs:remaining()}) as NativeOperationOutcome;
        result.evidenceRefs = [...new Set([...result.evidenceRefs,...result.action.evidenceRefs])];
        await attach("acted-once");
      }
      const observation = await op<Observation>("wait",{selector:blocker,condition:"visible",expected:false,timeoutMs:remaining()});
      result.after = await capture(observation);
      if (result.after.visibleMatches !== 0) throw new OpError("INTERRUPTION_STILL_VISIBLE",result);
      result.status = "handled";
    }
    await attach("completed");
    return result;
  });
}
