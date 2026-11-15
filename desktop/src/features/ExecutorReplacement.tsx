import { useEffect, useRef, useState } from "react";
import {
  call,
  requestReference,
  StudioError,
  type StudioRequestReference,
} from "../bridge";
import type {
  Device,
  ExecutorReplacement as Replacement,
} from "../generated/protocol";

type Locator = {
  version: 1;
  workspace: string;
  deviceId: string;
  replacementId: string;
  request: StudioRequestReference;
  settled: boolean;
  priorRequests?: StudioRequestReference[];
};
type View = {
  scope: string;
  busy: boolean;
  locator?: Locator;
  plan?: Replacement;
  planNotCreated?: boolean;
  error: string;
  storageError?: string;
};
const key = (workspace: string, deviceId: string) =>
  "vilox:executor-replacement:" + JSON.stringify([workspace, deviceId]);
const message = (error: unknown) =>
  error instanceof StudioError
    ? `${error.code}: ${error.message}`
    : error instanceof Error
      ? error.message
      : "原替换请求未确认";
function parse(raw: string, workspace: string, deviceId: string): Locator {
  const v: unknown = JSON.parse(raw);
  if (!v || typeof v !== "object")
    throw Error("原替换定位符无效，未覆盖或派发。");
  const x = v as Partial<Locator>,
    r = x.request;
  if (
    x.version !== 1 ||
    x.workspace !== workspace ||
    x.deviceId !== deviceId ||
    typeof x.replacementId !== "string" ||
    !x.replacementId ||
    typeof x.settled !== "boolean" ||
    !r ||
    r.workspaceId !== workspace ||
    ![
      "device.executorReplacement.plan",
      "device.executorReplacement.execute",
    ].includes(r.method) ||
    !/^\d+:[A-Za-z0-9_-]{16,}$/.test(r.requestId)
  )
    throw Error("原替换定位符作用域无效，未覆盖或派发。");
  if (
    x.priorRequests !== undefined &&
    (!Array.isArray(x.priorRequests) ||
      x.priorRequests.some(
        (p) =>
          !p ||
          p.workspaceId !== workspace ||
          ![
            "device.executorReplacement.plan",
            "device.executorReplacement.execute",
          ].includes(p.method) ||
          !/^\d+:[A-Za-z0-9_-]{16,}$/.test(p.requestId),
      ))
  )
    throw Error("原替换请求链无效，未覆盖或派发。");
  return x as Locator;
}

// Only public IDs/request references survive remount. APK contents, setup
// credentials and native input results are never copied into localStorage.
export function ExecutorReplacement({
  workspace,
  device,
  online,
}: {
  workspace: string;
  device: Device;
  online: boolean;
}) {
  const scope = JSON.stringify([
    workspace,
    device.deviceId,
    device.preparationId,
    device.epoch,
    device.sessionId,
  ]);
  const live = useRef({ workspace, device, online, scope });
  live.current = { workspace, device, online, scope };
  const epoch = useRef(0),
    saved = useRef<string | null>(null);
  const [view, setView] = useState<View>({ scope, busy: false, error: "" });
  const [artifact, setArtifact] = useState(""),
    [testArtifact, setTestArtifact] = useState(""),
    [confirmed, setConfirmed] = useState(false);
  useEffect(() => {
    epoch.current++;
    setArtifact("");
    setTestArtifact("");
    setConfirmed(false);
    const initial: View = { scope, busy: false, error: "" };
    try {
      saved.current = localStorage.getItem(key(workspace, device.deviceId));
      if (saved.current)
        initial.locator = parse(saved.current, workspace, device.deviceId);
    } catch (error) {
      initial.storageError = message(error);
    }
    setView(initial);
    return () => {
      epoch.current++;
    };
  }, [scope, online, workspace, device.deviceId]);
  const current = view.scope === scope;
  const unavailable =
    !current || !online || !workspace || view.busy || !!view.storageError;
  function persist(locator: Locator, expected: string | null) {
    const storageKey = key(locator.workspace, locator.deviceId);
    if (localStorage.getItem(storageKey) !== expected)
      throw Error("原替换定位符已变化；未覆盖或再次派发，请重新打开面板。");
    const raw = JSON.stringify(locator);
    localStorage.setItem(storageKey, raw);
    return raw;
  }
  async function work(
    fn: (
      owner: typeof live.current,
      valid: () => boolean,
      publish: (patch: Partial<View>) => void,
    ) => Promise<void>,
  ) {
    if (unavailable) return;
    const owner = live.current,
      ticket = epoch.current;
    const valid = () =>
      ticket === epoch.current &&
      live.current.scope === owner.scope &&
      live.current.online;
    const publish = (patch: Partial<View>) => {
      if (valid()) setView((v) => ({ ...v, ...patch }));
    };
    publish({ busy: true, error: "" });
    try {
      await fn(owner, valid, publish);
    } catch (error) {
      publish({ error: message(error) });
    } finally {
      publish({ busy: false });
    }
  }
  async function readPlan(locator: Locator) {
    const plan = await call(
      "device.executorReplacement.get",
      locator.workspace,
      { replacementId: locator.replacementId },
    );
    if (
      plan.replacementId !== locator.replacementId ||
      plan.deviceId !== locator.deviceId ||
      plan.workspaceId !== locator.workspace
    )
      throw Error("原替换记录身份不一致。");
    return plan;
  }
  async function inspect(locator: Locator) {
    // request.status is scoped by the Engine to the authenticated principal,
    // workspace and exact original method/request ID. A missing plan alone
    // cannot prove that a pending request will never create it.
    const status =
      locator.request.method === "device.executorReplacement.plan" ||
      !locator.settled
        ? await call("request.status", locator.workspace, {
            method: locator.request.method,
            requestId: locator.request.requestId,
          })
        : undefined;
    try {
      return { status, plan: await readPlan(locator), planNotCreated: false };
    } catch (error) {
      if (
        locator.request.method !== "device.executorReplacement.plan" ||
        status?.status !== "complete" ||
        !status.result?.error ||
        !(error instanceof StudioError) ||
        error.code !== "NOT_FOUND"
      )
        throw error;
      return { status, plan: undefined, planNotCreated: true };
    }
  }
  const plan = () =>
    work(async (owner, valid, publish) => {
      if (view.locator) throw Error("请先核对原替换记录，未派发新计划。");
      if (
        !owner.device.preparationId ||
        !artifact.trim() ||
        (owner.device.platform === "harmony" && !testArtifact.trim())
      )
        throw Error(
          "需要当前原接入 ID 和明确的替换文件；HarmonyOS 须同时指定 main/test HAP。",
        );
      const request = requestReference(
        "device.executorReplacement.plan",
        owner.workspace,
      );
      const locator: Locator = {
        version: 1,
        workspace: owner.workspace,
        deviceId: owner.device.deviceId,
        replacementId: "replace_" + crypto.randomUUID(),
        request,
        settled: false,
      };
      const expected = saved.current,
        raw = persist(locator, expected);
      saved.current = raw;
      publish({ locator, plan: undefined, planNotCreated: false });
      const result = await call(
        "device.executorReplacement.plan",
        owner.workspace,
        {
          replacementId: locator.replacementId,
          deviceId: owner.device.deviceId,
          preparationId: owner.device.preparationId,
          artifact: artifact.trim(),
          ...(owner.device.platform === "harmony"
            ? { testArtifact: testArtifact.trim() }
            : {}),
        },
        request.requestId,
      );
      if (
        result.replacementId !== locator.replacementId ||
        result.deviceId !== locator.deviceId ||
        result.workspaceId !== locator.workspace ||
        result.preparationId !== owner.device.preparationId
      )
        throw Error("替换计划身份不一致，保留原请求。");
      const settled = { ...locator, settled: true };
      const updated = persist(settled, raw);
      if (valid()) saved.current = updated;
      publish({ locator: settled, plan: result });
    });
  const query = () =>
    work(async (_owner, valid, publish) => {
      let locator = view.locator;
      if (!locator) return;
      const expected = saved.current;
      publish({ planNotCreated: false });
      const result = await inspect(locator),
        status = result.status;
      if (!valid()) return;
      if (!locator.settled && status?.status === "complete" && status.result) {
        const settled = { ...locator, settled: true };
        const updated = persist(settled, expected);
        if (valid()) saved.current = updated;
        locator = settled;
      }
      publish({
        locator,
        plan: result.plan,
        planNotCreated: result.planNotCreated,
        error: status?.result?.error
          ? `${status.result.error.code}: ${status.result.error.message}`
          : status && (status.status !== "complete" || !status.result)
            ? `原请求 ${status.status}；仅核对原计划。卸载未知时不会再次派发。`
            : "",
      });
    });
  const execute = () =>
    work(async (owner, valid, publish) => {
      const locator = view.locator,
        result = view.plan;
      if (
        !confirmed ||
        !locator ||
        !result ||
        result.releasedAt ||
        !["planned", "closing", "retired", "preparing", "failed"].includes(
          result.state,
        ) ||
        (result.state === "failed" &&
          !["host", "resources", "prepare"].includes(result.stage)) ||
        (result.preparationId !== owner.device.preparationId &&
          !(
            result.stage === "prepare" &&
            result.newPreparationId === owner.device.preparationId
          ))
      )
        throw Error("没有当前设备代次下已确认的可执行计划。");
      setConfirmed(false);
      const request = requestReference(
          "device.executorReplacement.execute",
          owner.workspace,
        ),
        pending = {
          ...locator,
          request,
          settled: false,
          priorRequests: [
            ...(locator.priorRequests ?? []),
            ...(!locator.settled ? [locator.request] : []),
          ],
        };
      const raw = persist(pending, saved.current);
      saved.current = raw;
      publish({ locator: pending, plan: undefined, planNotCreated: false });
      const done = await call(
        "device.executorReplacement.execute",
        owner.workspace,
        { replacementId: locator.replacementId },
        request.requestId,
      );
      if (
        done.replacementId !== locator.replacementId ||
        done.deviceId !== locator.deviceId ||
        done.workspaceId !== locator.workspace
      )
        throw Error("替换回执身份不一致，保留原请求。");
      const settled = { ...pending, settled: true };
      const updated = persist(settled, raw);
      if (valid()) saved.current = updated;
      publish({ locator: settled, plan: done });
    });
  const clear = () =>
    work(async (_owner, valid, publish) => {
      const locator = view.locator;
      if (!locator) return;
      const expected = saved.current;
      if (view.planNotCreated) {
        publish({ planNotCreated: false });
        const result = await inspect(locator);
        if (!result.planNotCreated) {
          publish({ plan: result.plan });
          throw Error("未确认原计划请求已失败且未生成计划，保留定位符。");
        }
      } else {
        const result = await readPlan(locator);
        if (
          result.state !== "completed" &&
          result.state !== "planned" &&
          !result.releasedAt
        )
          throw Error("原替换仍占有资源，保留定位符。");
      }
      if (!valid()) return;
      const storageKey = key(locator.workspace, locator.deviceId);
      if (localStorage.getItem(storageKey) !== expected)
        throw Error("定位符已变化，未清除。");
      localStorage.removeItem(storageKey);
      if (valid()) saved.current = null;
      publish({
        locator: undefined,
        plan: undefined,
        planNotCreated: false,
        error: "",
      });
    });
  if (device.platform !== "android" && device.platform !== "harmony")
    return null;
  return (
    <section aria-label="显式替换执行器" style={{ overflowWrap: "anywhere" }}>
      <h3>
        显式替换 {device.platform === "harmony" ? "HarmonyOS" : "Android"}{" "}
        执行器
      </h3>
      <p>
        关闭此设备当前账户下的 dev.vilox.mobile
        专有执行源，核对整包退出和卸载终态后，
        用已校验的替换文件重新接入。卸载会丢弃 Agent
        私有数据，包括遗留抓包记录； 不会更改历史未知输入或抓包的结果。
      </p>
      {!online && (
        <p role="alert">执行引擎连接尚未就绪；保留原定位符，不派发。</p>
      )}
      {current && view.storageError && (
        <p role="alert">本机定位符不可用：{view.storageError}</p>
      )}
      {current && view.error && <p role="alert">{view.error}</p>}
      {current && view.locator ? (
        <>
          <p>
            原替换：<code>{view.locator.replacementId}</code>
          </p>
          {view.locator.priorRequests?.map((r) => (
            <p key={r.requestId}>
              保留的原请求：<code>{r.requestId}</code>
            </p>
          ))}
          <p>
            原请求：<code>{view.locator.request.requestId}</code> ·{" "}
            {view.locator.settled ? "回执已收到" : "回执未确认；先核对原计划"}
          </p>
          <button disabled={unavailable} onClick={() => void query()}>
            查询原替换请求与记录
          </button>
          {view.planNotCreated && (
            <>
              <p>原计划请求已失败，已确认未生成替换计划；原请求历史仍保留。</p>
              <button disabled={unavailable} onClick={() => void clear()}>
                核对未生成计划并清除本机定位符
              </button>
            </>
          )}
          {view.plan && (
            <>
              <p>
                阶段：{view.plan.stage} · 状态：
                <strong>{view.plan.state}</strong>
              </p>
              <p>
                原接入：<code>{view.plan.preparationId}</code> · 版本{" "}
                {view.plan.preparationRevision}
              </p>
              <p>
                硬件：<code>{view.plan.platformIdentityRef}</code> · 用户：
                {view.plan.userId}
              </p>
              <p>唯一卸载范围：{view.plan.packageIds.join("、")}</p>
              <p>
                替换主文件 SHA256：<code>{view.plan.artifactHash}</code>
              </p>
              {view.plan.testArtifactHash && (
                <p>
                  替换 test HAP SHA256：
                  <code>{view.plan.testArtifactHash}</code>
                </p>
              )}
              <p>
                新接入：<code>{view.plan.newPreparationId}</code>
              </p>
              {view.plan.proofRef && (
                <p>
                  包级退休证明：<code>{view.plan.proofRef}</code>
                </p>
              )}
              {view.plan.errorCode && <p role="alert">{view.plan.errorCode}</p>}
              {!view.plan.releasedAt &&
                (["planned", "closing", "retired", "preparing"].includes(
                  view.plan.state,
                ) ||
                  (view.plan.state === "failed" &&
                    ["host", "resources", "prepare"].includes(
                      view.plan.stage,
                    ))) && (
                  <>
                    <label>
                      <input
                        type="checkbox"
                        checked={confirmed}
                        onChange={(e) => setConfirmed(e.target.checked)}
                        disabled={unavailable}
                      />
                      我已核对本计划的设备、账户、接入和全部替换文件，批准卸载此专有
                      Agent 并丢弃其私有数据
                    </label>
                    <button
                      disabled={
                        unavailable ||
                        !confirmed ||
                        (view.plan.preparationId !== device.preparationId &&
                          !(
                            view.plan.stage === "prepare" &&
                            view.plan.newPreparationId === device.preparationId
                          ))
                      }
                      onClick={() => void execute()}
                    >
                      {view.plan.stage === "prepare"
                        ? "处理原新接入：未派发则继续，已有记录则关闭资源"
                        : view.plan.state === "planned"
                          ? "确认替换此执行器"
                          : "继续此原计划的已准入阶段"}
                    </button>
                  </>
                )}
              {(view.plan.state === "completed" ||
                view.plan.state === "planned" ||
                !!view.plan.releasedAt) && (
                <button disabled={unavailable} onClick={() => void clear()}>
                  {view.plan.state === "planned"
                    ? "核对未执行计划并清除本机定位符"
                    : "核对已结束并清除本机定位符"}
                </button>
              )}
            </>
          )}
        </>
      ) : (
        <>
          <label>
            替换主文件绝对路径
            <input
              aria-label="替换主文件绝对路径"
              value={artifact}
              onChange={(e) => setArtifact(e.target.value)}
              disabled={unavailable}
            />
          </label>
          {device.platform === "harmony" && (
            <label>
              替换 test HAP 绝对路径
              <input
                aria-label="替换 test HAP 绝对路径"
                value={testArtifact}
                onChange={(e) => setTestArtifact(e.target.value)}
                disabled={unavailable}
              />
            </label>
          )}
          <button
            disabled={
              unavailable ||
              !device.preparationId ||
              !!device.holdId ||
              !!device.activeInputId ||
              !artifact.trim() ||
              (device.platform === "harmony" && !testArtifact.trim())
            }
            onClick={() => void plan()}
          >
            读取并冻结替换计划
          </button>
        </>
      )}
    </section>
  );
}
