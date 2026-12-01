import type {
  AppSDKCallParams,
  AppSDKCallResult,
  MethodName,
  MethodParams,
  MethodResult,
  RecordingInputResult,
  RecordingSession,
} from "./generated/protocol";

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
type Locator = { recordingId?: string };
export type RecordingSDKParams = Omit<AppSDKCallParams, "inputId">;
export type RecordingView = {
  key: string;
  value?: RecordingSession;
  busy: boolean;
  message: string;
  sdk?: { operationId: string; result: AppSDKCallResult };
};

export function recordingClient(
  owner: Identity,
  io: {
    invoke: Invoke;
  },
  changed: (value: RecordingView) => void,
) {
  let attached = true,
    locator: Locator = {},
    view: RecordingView = { key: owner.key, busy: false, message: "" };
  function update(patch: Partial<RecordingView>) {
    view = { ...view, ...patch };
    if (attached) changed(view);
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
      throw new Error("录制回执与当前 hold/session 不一致。");
    locator = { recordingId: value.recordingId };
    update({
      value,
      message: value.errorCode
        ? `录制未完整完成：${value.errorCode}。`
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
      throw new Error("录制输入回执不属于当前操作。");
    accept(value.recording);
    if (value.sdk && operationId)
      update({ sdk: { operationId, result: value.sdk } });
  }
  async function mutation<
    M extends "recording.start" | "recording.stop" | "recording.input",
  >(method: M, params: MethodParams<M>, operationId?: string) {
    if (view.busy) throw new Error("录制操作正在进行。");
    update({ busy: true, message: "" });
    try {
      const result = await io.invoke(method, owner.workspace, params);
      if ("recording" in result) acceptInput(result, operationId);
      else accept(result);
      return result;
    } catch (error) {
      update({ message: error instanceof Error ? error.message : "录制请求失败。" });
      throw error;
    } finally {
      update({ busy: false });
    }
  }
  return {
    snapshot: () => view,
    attach() {
      attached = true;
      update({});
    },
    detach() {
      attached = false;
    },
    async read() {
      if (view.busy) return;
      update({ busy: true });
      try {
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
      view.value.pendingOperationId
    )
      throw new Error("录制未准入或当前 SDK 操作未完成");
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
