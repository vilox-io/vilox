import { useEffect, useState } from "react";
import { call, requestReference, type StudioRequestReference } from "../bridge";
import { json } from "../components/ui";
import type {
  NetworkDecoder,
  NetworkDecoderContext,
  NetworkDecoderStreamCloseResult,
  NetworkDecoderStreamRecord,
  NetworkDecoderStreamSession,
} from "../generated/protocol";

type Scope = {
  workspace: string;
  flowId: string;
  pluginId: string;
  pluginVersion: string;
  decoderId: string;
  contextId?: string;
  contextHash?: string;
  contextEvidenceId?: string;
};
type Pending = {
  kind: "open" | "close";
  request: StudioRequestReference;
  sessionId?: string;
};
type Stored = {
  scope: Scope;
  session?: NetworkDecoderStreamSession;
  pending?: Pending;
  stopRequested: boolean;
  processClosed: boolean;
};
type View = Omit<Stored, "scope"> & {
  records: NetworkDecoderStreamRecord[];
  highWatermark: string;
  reading: boolean;
  working: boolean;
  error: string;
  blocked: boolean;
};
const scopeKey = (scope: Scope) =>
  JSON.stringify([
    scope.workspace,
    scope.flowId,
    scope.pluginId,
    scope.pluginVersion,
    scope.decoderId,
    scope.contextId ?? "",
    scope.contextHash ?? "",
    scope.contextEvidenceId ?? "",
  ]);
const emptyView = (): View => ({
  session: undefined,
  pending: undefined,
  stopRequested: false,
  processClosed: false,
  records: [],
  highWatermark: "",
  reading: false,
  working: false,
  error: "",
  blocked: false,
});

function matches(session: NetworkDecoderStreamSession, scope: Scope) {
  return (
    !!session?.sessionId &&
    session.workspaceId === scope.workspace &&
    session.flowId === scope.flowId &&
    session.pluginId === scope.pluginId &&
    session.pluginVersion === scope.pluginVersion &&
    session.decoderId === scope.decoderId &&
    session.contextId === scope.contextId &&
    (!scope.contextId ||
      (session.contextHash === scope.contextHash &&
        session.contextEvidenceId === scope.contextEvidenceId))
  );
}

// Keep one immutable owner across A→B→A. A late open and its cleanup must share
// the same original locator instead of overwriting a newer close request.
const owners = new Map<string, ReturnType<typeof createOwner>>();
function createOwner(scope: Scope) {
  const key = scopeKey(scope),
    storageKey = "vilox:decoder-stream:" + key,
    listeners = new Set<(view: View) => void>();
  let view = emptyView(),
    connected = false,
    cursor = "",
    readEpoch = 0,
    inFlight = 0,
    savedMetadata: string | undefined;
  function update(patch: Partial<View>) {
    view = { ...view, ...patch };
    for (const listener of listeners) listener(view);
  }
  function metadata(): Stored {
    return {
      scope,
      session: view.session,
      pending: view.pending,
      stopRequested: view.stopRequested,
      processClosed: view.processClosed,
    };
  }
  function save() {
    const serialized = JSON.stringify(metadata());
    window.localStorage.setItem(storageKey, serialized);
    savedMetadata = serialized;
  }
  function pause() {
    readEpoch++;
    update({ reading: false });
  }
  function release() {
    if (
      listeners.size ||
      !view.processClosed ||
      view.pending ||
      view.working ||
      inFlight ||
      savedMetadata !== JSON.stringify(metadata())
    )
      return;
    // Output stays in Engine's original session history. A returning view reads
    // it from the beginning; only its exact durable locator survives locally.
    cursor = "";
    update({ records: [], highWatermark: "", reading: false });
    if (owners.get(key) === owner) owners.delete(key);
  }
  function verify(session: NetworkDecoderStreamSession) {
    if (
      !matches(session, scope) ||
      (view.session &&
        (session.sessionId !== view.session.sessionId ||
          session.principalId !== view.session.principalId ||
          session.manifestHash !== view.session.manifestHash ||
          session.initEvidenceId !== view.session.initEvidenceId ||
          session.resourceId !== view.session.resourceId))
    )
      throw new Error("流式会话回执不属于原工作区、流量、插件版本或上下文");
  }
  try {
    const raw = window.localStorage.getItem(storageKey);
    if (raw) {
      const stored = JSON.parse(raw) as Stored;
      if (
        scopeKey(stored.scope) !== scopeKey(scope) ||
        (stored.session && !matches(stored.session, scope)) ||
        (stored.pending &&
          (stored.pending.request.workspaceId !== scope.workspace ||
            !stored.pending.request.requestId ||
            !["open", "close"].includes(stored.pending.kind) ||
            stored.pending.request.method !==
              "network.decodeStream." + stored.pending.kind ||
            (stored.pending.kind === "close" &&
              stored.pending.sessionId !== stored.session?.sessionId)))
      )
        throw new Error("流式解码原请求定位信息无效；未创建新会话");
      view = { ...view, ...stored };
      savedMetadata = JSON.stringify(metadata());
    }
  } catch (cause) {
    view = {
      ...view,
      blocked: true,
      error: cause instanceof Error ? cause.message : "原会话定位信息不可读",
    };
  }

  async function read() {
    if (
      !connected ||
      !listeners.size ||
      !view.session ||
      view.pending ||
      view.reading ||
      view.blocked
    )
      return;
    const epoch = ++readEpoch;
    inFlight++;
    update({ reading: true, error: "" });
    try {
      for (;;) {
        const page = await call("network.decodeStream.read", scope.workspace, {
          sessionId: view.session!.sessionId,
          ...(cursor ? { cursor } : {}),
          limit: 50,
          wait: !view.stopRequested && view.session!.state === "open",
        });
        if (epoch !== readEpoch || !connected || !listeners.size) return;
        verify(page.session);
        if (
          page.records.some((record) => record.output.flowId !== scope.flowId)
        )
          throw new Error("增量记录不属于原流量");
        cursor = page.nextCursor || page.resumeCursor;
        update({
          session: page.session,
          records: [...view.records, ...page.records],
          highWatermark: page.highWatermark,
          processClosed: view.processClosed || page.session.state === "closed",
        });
        save();
        if (
          !page.nextCursor &&
          (page.session.state !== "open" || view.stopRequested)
        )
          return;
      }
    } catch (cause) {
      if (epoch === readEpoch)
        update({
          error:
            cause instanceof Error
              ? cause.message
              : "流式读取未确认；可只读继续原会话",
        });
    } finally {
      if (epoch === readEpoch) update({ reading: false });
      inFlight--;
      release();
    }
  }
  async function accept(value: unknown, original: Pending) {
    if (original.kind === "open") {
      const session = value as NetworkDecoderStreamSession;
      verify(session);
      update({
        session,
        pending: undefined,
        working: false,
        processClosed: session.state === "closed",
      });
      try {
        save();
      } catch (cause) {
        update({ pending: original });
        throw cause;
      }
      if (!listeners.size) await stop(true);
      else void read();
    } else {
      const result = value as NetworkDecoderStreamCloseResult;
      if (result?.sessionId !== original.sessionId || !result.closed)
        throw new Error("原进程关闭尚未确认；保留原关闭请求");
      // A close receipt proves process retirement, never source completeness.
      update({ pending: undefined, processClosed: true });
      try {
        save();
      } catch (cause) {
        update({ pending: original });
        throw cause;
      }
      void read();
    }
  }
  async function start() {
    if (
      !connected ||
      view.working ||
      view.pending ||
      view.blocked ||
      (view.session && !view.processClosed)
    )
      return;
    const original: Pending = {
      kind: "open",
      request: requestReference("network.decodeStream.open", scope.workspace),
    };
    pause();
    const previous = view,
      previousCursor = cursor;
    cursor = "";
    update({ ...emptyView(), pending: original, working: true });
    try {
      save();
    } catch {
      cursor = previousCursor;
      update({ ...previous, error: "无法保留原打开请求，尚未派发" });
      return;
    }
    inFlight++;
    try {
      const session = await call(
        "network.decodeStream.open",
        scope.workspace,
        {
          flowId: scope.flowId,
          pluginId: scope.pluginId,
          pluginVersion: scope.pluginVersion,
          decoderId: scope.decoderId,
          ...(scope.contextId ? { contextId: scope.contextId } : {}),
        },
        original.request.requestId,
      );
      await accept(session, original);
    } catch (cause) {
      update({
        error:
          (cause instanceof Error ? cause.message : "打开回执未确认") +
          "；只读核查原请求，不会重新打开",
      });
    } finally {
      update({ working: false });
      inFlight--;
      release();
    }
  }
  async function stop(cleanup = false) {
    if (
      !view.session ||
      view.processClosed ||
      view.pending ||
      view.blocked ||
      view.working
    )
      return;
    pause();
    update({ stopRequested: true });
    if (!connected) {
      update({ error: "执行引擎连接尚未就绪，原会话关闭未确认；请回到此流量核查并停止原会话" });
      try {
        save();
      } catch {
        update({ error: "执行引擎连接尚未就绪且原会话定位信息未保存；进程关闭未确认" });
      }
      return;
    }
    const original: Pending = {
      kind: "close",
      request: requestReference("network.decodeStream.close", scope.workspace),
      sessionId: view.session.sessionId,
    };
    update({ pending: original, working: true, error: "" });
    try {
      save();
    } catch {
      update({
        pending: undefined,
        working: false,
        error: "无法保留原关闭请求，尚未派发；原会话仍未确认关闭",
      });
      return;
    }
    inFlight++;
    try {
      const result = await call(
        "network.decodeStream.close",
        scope.workspace,
        { sessionId: original.sessionId! },
        original.request.requestId,
      );
      await accept(result, original);
    } catch (cause) {
      update({
        error:
          (cleanup ? "旧范围清理：" : "") +
          (cause instanceof Error ? cause.message : "关闭回执未确认") +
          "；不重发关闭，请只读核查原请求",
      });
    } finally {
      update({ working: false });
      inFlight--;
      release();
    }
  }
  async function reconcile() {
    if (!connected || !view.pending || view.working) return;
    const original = view.pending;
    update({ working: true, error: "" });
    inFlight++;
    try {
      const receipt = await call(
        "request.status",
        original.request.workspaceId,
        {
          method: original.request.method,
          requestId: original.request.requestId,
        },
      );
      if (receipt.status !== "complete" || !receipt.result) {
        update({ error: "原请求仍未确认；保留原定位信息，不重发" });
        return;
      }
      if (receipt.result.error) {
        update({
          error:
            receipt.result.error.code +
            " · 原请求返回错误，未据此确认会话关闭或解码完整",
        });
        return;
      }
      await accept(receipt.result.result, original);
    } catch (cause) {
      update({
        error: cause instanceof Error ? cause.message : "原请求查询失败",
      });
    } finally {
      update({ working: false });
      inFlight--;
      release();
    }
  }
  const owner = {
    current: () => view,
    start,
    stop,
    reconcile,
    read,
    online(value: boolean) {
      connected = value;
      if (!value) pause();
      else if (!view.stopRequested || view.processClosed) void read();
    },
    attach(listener: (view: View) => void) {
      listeners.add(listener);
      listener(view);
      return () => {
        listeners.delete(listener);
        if (!listeners.size) {
          pause();
          void stop(true);
          release();
        }
      };
    },
  };
  return owner;
}

export function StreamDecoder({
  workspace,
  flowId,
  online,
  decoder,
  context,
  contextValid,
}: {
  workspace: string;
  flowId: string;
  online: boolean;
  decoder?: NetworkDecoder;
  context?: NetworkDecoderContext;
  contextValid: boolean;
}) {
  const scope: Scope | undefined =
    decoder?.streaming && contextValid
      ? {
          workspace,
          flowId,
          pluginId: decoder.pluginId,
          pluginVersion: decoder.pluginVersion,
          decoderId: decoder.decoderId,
          ...(context
            ? {
                contextId: context.contextId,
                contextHash: context.hash,
                contextEvidenceId: context.evidenceId,
              }
            : {}),
        }
      : undefined;
  const key = scope ? scopeKey(scope) : "";
  let owner = key ? owners.get(key) : undefined;
  if (scope && !owner) {
    owner = createOwner(scope);
    owners.set(key, owner);
  }
  const [shown, setShown] = useState<{ owner?: typeof owner; view: View }>(
    () => ({ view: emptyView() }),
  );
  useEffect(() => {
    setShown({ owner, view: emptyView() });
    return owner?.attach((view) => setShown({ owner, view }));
  }, [owner]);
  const view = shown.owner === owner ? shown.view : emptyView();
  useEffect(() => {
    owner?.online(online);
  }, [owner, online]);
  const enabled =
    online && !!decoder?.enabled && !decoder.problem && contextValid;
  return (
    <section className="details-card" aria-label="流式解码 Workbench">
      <h4>流式解码 Workbench</h4>
      {!decoder ? (
        <p>先明确选择已安装的解码器。</p>
      ) : !decoder.streaming ? (
        <p>此版本解码器未声明流式能力，不能开启增量会话。</p>
      ) : (
        <>
          <p>
            固定流量 <code>{flowId}</code> · {decoder.pluginId}{" "}
            {decoder.pluginVersion} · {decoder.decoderId} · 上下文{" "}
            <code>{context?.contextId || "无配置上下文"}</code>
          </p>
          <p className="muted">
            记录随真实来源前缀到达；不等待 EOF
            才展示。停止只关闭本会话进程，不证明来源或解码完整。
          </p>
          <div className="actions">
            <button
              disabled={
                !enabled ||
                view.working ||
                !!view.pending ||
                view.blocked ||
                (!!view.session && !view.processClosed)
              }
              onClick={() => void owner?.start()}
            >
              开始流式解码
            </button>
            <button
              disabled={
                !online ||
                view.working ||
                !!view.pending ||
                !view.session ||
                view.processClosed
              }
              onClick={() => void owner?.stop()}
            >
              停止原流式会话
            </button>
            <button
              disabled={
                !online ||
                view.working ||
                !!view.pending ||
                !view.session ||
                view.reading
              }
              onClick={() => void owner?.read()}
            >
              只读继续原会话
            </button>
          </div>
          {view.pending && (
            <p role="status">
              {view.pending.kind === "open" ? "打开" : "关闭"}原请求{" "}
              <code>{view.pending.request.requestId}</code>
              <button
                disabled={!online || view.working}
                onClick={() => void owner?.reconcile()}
              >
                只读核查原流式请求
              </button>
            </p>
          )}
          {view.session && (
            <div role="status">
              <p>
                原会话 <code>{view.session.sessionId}</code> · 所有者{" "}
                <code>{view.session.principalId}</code>
              </p>
              <p>
                进程状态：
                <strong>
                  {view.processClosed
                    ? "closed（关闭已确认）"
                    : view.session.state}
                </strong>{" "}
                · 解码状态：<strong>{view.session.status}</strong> · pending：
                {String(view.session.pending)} · complete：
                {String(view.session.complete)}
              </p>
              <p>
                固定 manifest{" "}
                <code>{view.session.manifestHash || "未提供"}</code> · context
                hash <code>{view.session.contextHash}</code> · 初始化证据{" "}
                <code>{view.session.initEvidenceId}</code>
              </p>
              <p>
                来源序号 <code>{view.session.sourceSequence}</code> · 记录水位{" "}
                <code>{view.highWatermark || "尚未读取"}</code> ·{" "}
                {view.reading ? "正在读取／等待真实增量" : "当前未订阅读取"}
              </p>
              {view.session.error && (
                <p>
                  {view.session.error.code} · {view.session.error.message}
                </p>
              )}
            </div>
          )}
          {view.error && <p role="alert">{view.error}</p>}
          {!online && <p>执行引擎连接尚未就绪，已停止显示旧读取回执；原请求仍保留。</p>}
          <ol className="trace-timeline">
            {view.records.map((record) => (
              <li key={record.sequence} data-stream-record={record.sequence}>
                <strong>
                  记录 {record.sequence} · {record.type}
                </strong>
                <p>
                  sourceSequence：<code>{record.sourceSequence}</code> ·
                  记录证据 <code>{record.evidenceId}</code>
                </p>
                <p>
                  来源证据：
                  {record.sourceEvidenceIds.map((id) => (
                    <code key={id}>{id} </code>
                  ))}
                </p>
                <p>
                  status：{record.output.status} · pending：
                  {String(record.pending)} · terminal：{String(record.terminal)}{" "}
                  · complete：{String(record.complete)}
                </p>
                {record.error && (
                  <p>
                    {record.error.code} · {record.error.message}
                  </p>
                )}
                <details open>
                  <summary>原始 output</summary>
                  <pre>{json(record.output)}</pre>
                </details>
              </li>
            ))}
          </ol>
        </>
      )}
    </section>
  );
}
