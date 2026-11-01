import type {
  AppSDKCallParams,
  AppSDKCallResult,
  MethodName,
  MethodParams,
  MethodResult,
  RecordingInputResult,
  RecordingSession,
} from "./generated/protocol";
import type { StudioRequestReference } from "./bridge";

type Invoke = <M extends MethodName>(
  method: M,
  workspace: string,
  params: MethodParams<M>,
  requestId?: string,
) => Promise<MethodResult<M>>;
type Identity = {
  workspace: string;
  device: string;
  hold: string;
  epoch: string;
  session: string;
  key: string;
};
type Locator = {
  recordingId?: string;
  pending?: StudioRequestReference;
  operationId?: string;
};
export type RecordingSDKParams = Omit<AppSDKCallParams, "inputId">;
export type RecordingView = {
  key: string;
  value?: RecordingSession;
  busy: boolean;
  pending?: StudioRequestReference;
  message: string;
  sdk?: { operationId: string; result: AppSDKCallResult };
};

// Only the exact session/request locator is kept locally. Engine owns source,
// selectors, settlement and draft publication, including when this view closes.
export function recordingClient(
  owner: Identity,
  io: {
    invoke: Invoke;
    reference: (method: string, workspace: string) => StudioRequestReference;
    storage: Pick<Storage, "getItem" | "setItem">;
  },
  changed: (value: RecordingView) => void,
) {
  const storageKey =
    "vilox:recording-session:" +
    JSON.stringify([
      owner.workspace,
      owner.device,
      owner.hold,
      owner.epoch,
      owner.session,
    ]);
  let attached = true,
    locator: Locator = {},
    view: RecordingView = { key: owner.key, busy: false, message: "" };
  try {
    const raw = io.storage.getItem(storageKey);
    if (raw) {
      const value = JSON.parse(raw) as Locator;
      if (
        (value.recordingId !== undefined &&
          typeof value.recordingId !== "string") ||
        (value.pending &&
          (value.pending.workspaceId !== owner.workspace ||
            !["recording.start", "recording.input", "recording.stop"].includes(
              value.pending.method,
            ) ||
            typeof value.pending.requestId !== "string")) ||
        (value.operationId !== undefined &&
          typeof value.operationId !== "string")
      )
        throw new Error("INVALID_RECORDING_LOCATOR");
      locator = value;
    }
  } catch {
    view.message = "本机录制定位符不可读取；未派发新录制。";
    view.busy = true;
  }
  view.pending = locator.pending;
  function update(patch: Partial<RecordingView>) {
    view = { ...view, ...patch };
    if (attached) changed(view);
  }
  function retain(next: Locator) {
    io.storage.setItem(storageKey, JSON.stringify(next));
    locator = next;
  }
  function accept(value: RecordingSession) {
    if (
      value.workspaceId !== owner.workspace ||
      value.deviceId !== owner.device ||
      value.holdId !== owner.hold ||
      value.epoch !== owner.epoch ||
      value.sessionId !== owner.session ||
      !value.recordingId ||
      (locator.recordingId && locator.recordingId !== value.recordingId)
    )
      throw new Error("录制回执与原 hold/session 不一致；请核查原请求。");
    try {
      retain({ recordingId: value.recordingId });
    } catch {
      update({
        value,
        pending: locator.pending,
        message:
          "Engine 已返回原结果；本机定位符未能清除。请只读核查，未再次提交。",
      });
      return;
    }
    update({
      value,
      pending: undefined,
      message: value.errorCode
        ? `录制未完整完成：${value.errorCode}。原步骤与请求保留。`
        : value.state === "stopped"
          ? "录制已结算并保存为 TypeScript 草稿。"
          : "",
    });
  }
  function acceptInput(value: RecordingInputResult, operationId?: string) {
    if (
      value.sdk &&
      (!operationId ||
        (value.input && value.input.inputId !== operationId) ||
        (value.sdk.input && value.sdk.input.inputId !== operationId))
    )
      throw new Error("录制输入回执不属于原 operationId；未确认完成。");
    accept(value.recording);
    if (value.sdk && operationId)
      update({ sdk: { operationId, result: value.sdk } });
  }
  async function mutation<
    M extends "recording.start" | "recording.stop" | "recording.input",
  >(method: M, params: MethodParams<M>, operationId?: string) {
    if (view.busy || locator.pending)
      throw new Error("原录制请求尚未核实；未再次提交。");
    const request = io.reference(method, owner.workspace);
    retain({ ...locator, pending: request, operationId });
    update({ busy: true, pending: request, message: "" });
    try {
      const result = await io.invoke(
        method,
        owner.workspace,
        params,
        request.requestId,
      );
      if ("recording" in result) acceptInput(result, operationId);
      else accept(result);
      return result;
    } catch (error) {
      update({
        message: "录制请求未确认或失败；设备操作不会重发。请只读核查原请求。",
      });
      throw error;
    } finally {
      update({ busy: false });
    }
  }
  return {
    snapshot: () => view,
    attach() {
      attached = true;
      update({ pending: locator.pending });
    },
    detach() {
      attached = false;
    },
    async read() {
      if (view.busy) return;
      update({ busy: true });
      try {
        if (locator.pending) {
          const pending = locator.pending;
          const receipt = await io.invoke("request.status", owner.workspace, {
            method: pending.method,
            requestId: pending.requestId,
          });
          if (receipt.status !== "complete" || !receipt.result) {
            update({ pending, message: "原请求仍未确认；未重发操作或保存。" });
            return;
          }
          if (receipt.result.error) {
            // The terminal API error permits reading the same recording, never
            // issuing the original input again or guessing that it succeeded.
            retain({ recordingId: locator.recordingId });
            update({
              pending: undefined,
              message: `原请求已失败：${receipt.result.error.code}。`,
            });
          } else {
            const result = receipt.result.result as unknown as
              | RecordingSession
              | RecordingInputResult;
            if ("recording" in result) acceptInput(result, locator.operationId);
            else accept(result);
          }
        }
        if (locator.recordingId)
          accept(
            await io.invoke("recording.status", owner.workspace, {
              recordingId: locator.recordingId,
            }),
          );
      } finally {
        update({ busy: false });
      }
    },
    start: () => mutation("recording.start", { holdId: owner.hold }),
    stop: () => {
      if (!locator.recordingId) throw new Error("录制身份尚未确认");
      return mutation("recording.stop", { recordingId: locator.recordingId });
    },
    input,
    sdkCall: (params: RecordingSDKParams) => input("app.sdk.call", params),
  };
  function input(
    operation: MethodParams<"recording.input">["operation"],
    params: Record<string, unknown>,
    observationId?: string,
  ) {
    if (
      !locator.recordingId ||
      view.value?.state !== "recording" ||
      view.value.pendingOperationId ||
      view.sdk?.result.settlement === "unknown"
    )
      throw new Error("录制未准入或原 SDK 操作尚未确认，未派发输入");
    const operationId = crypto.randomUUID();
    return mutation(
      "recording.input",
      {
        recordingId: locator.recordingId,
        operationId,
        operation,
        params,
        ...(observationId ? { observationId } : {}),
      },
      operationId,
    );
  }
}
