import { useEffect, useRef, useState } from "react";
import { call, StudioError } from "../bridge";
import type { Perform, Draft, Session } from "../types";
import type {
  Device,
  PreparationSummary,
  Workspace,
  Run,
  Hold,
  Observation,
  UINode,
  Attempt,
  CaseVersion,
  Flow,
  EvidenceItem,
} from "../generated/protocol";
import {
  Badge,
  Empty,
  Modal,
  DeviceChoices,
  date,
  json,
  names,
} from "../components/ui";
import { DevicePreparation } from "./DevicePreparation";
import { deviceState, canObserve, canInput, deviceCarriers } from "../device-state";
import { Preview } from "../Preview";
import { canvasPoint } from "../geometry";
export function DeviceCard({
  device: d,
  preparation,
  manualHold,
  workspace,
  online,
  perform,
  attention,
  onDraft,
}: {
  device: Device;
  preparation?: PreparationSummary;
  manualHold?: Hold;
  workspace: string;
  online: boolean;
  perform: Perform;
  attention: () => void;
  onDraft: () => void;
}) {
  const [preview, setPreview] = useState<"h264" | "screenshots" | null>(null);
  // Permission comes only from the current authenticated Studio snapshot.
  const hold = manualHold && manualHold.workspaceId === workspace &&
    manualHold.deviceId === d.deviceId && manualHold.holdId === d.holdId &&
    manualHold.ownerKind === "manual" &&
    ["active", "offline_hold", "needs_attention"].includes(manualHold.state)
      ? manualHold : null;
  const nativeReady = canObserve(d);
  const ownerKey = [workspace, d.deviceId, hold?.holdId ?? "", hold?.epoch ?? "", d.epoch].join(":");
  const sessionKey = [ownerKey, d.connectionGeneration ?? "", d.control?.providerInstance ?? "", d.control?.journalInstanceId ?? "", d.control?.controllerBinding ?? "", d.control?.status ?? "unprepared", nativeReady].join(":");
  const [frame, setFrame] = useState<{ key: string; observation: Observation; image: string } | null>(null);
  const [readyKey, setReadyKey] = useState("");
  const [unknownKey, setUnknownKey] = useState("");
  const [pendingKey, setPendingKey] = useState("");
  const [recoveringKey, setRecoveringKey] = useState("");
  const [sessionError, setSessionError] = useState<{ key: string; message: string } | null>(null);
  const pending = useRef("");
  const capture = useRef(0);
  const latest = useRef({ key: sessionKey, owner: ownerKey, online, mounted: true, controllable: false });
  const hasUnknown = unknownKey === ownerKey;
  const state = deviceState(d, preparation, hold, hasUnknown);
  const eligible = !!hold && nativeReady && !d.fenced && hold.state !== "needs_attention" && !d.activeInputId && !hasUnknown;
  latest.current = { ...latest.current, key: sessionKey, owner: ownerKey, online, controllable: eligible };
  const visibleFrame = frame?.key === sessionKey && eligible ? frame : null;
  const observation = visibleFrame?.observation ?? null;
  const image = visibleFrame?.image ?? "";
  const [recording, setRecording] = useState(false);
  const [recordNotice, setRecordNotice] = useState("");
  const [steps, setSteps] = useState<unknown[]>([]);
  const [selected, setSelected] = useState<UINode | null>(null);
  const [setup, setSetup] = useState(false);
  const preparationClosed=preparation?.state==="resources_closed";
  const [focused, setFocused] = useState(false);
  const acting = pendingKey === ownerKey || recoveringKey === sessionKey;
  const blocked = !online || !eligible || readyKey !== sessionKey || !observation || acting;
  function current(key: string) {
    return latest.current.mounted && latest.current.online && latest.current.key === key;
  }
  function sameOwner(owner: string) {
    return latest.current.mounted && latest.current.owner === owner;
  }
  useEffect(() => {
    latest.current.mounted = true;
    return () => { latest.current.mounted = false; capture.current++; };
  }, []);
  useEffect(() => {
    capture.current++;
    setFrame(null); setReadyKey(""); setRecoveringKey(""); setPreview(null); setSelected(null);
    setRecording(false); setSteps([]); setRecordNotice(""); setFocused(false);
    setSessionError(null);
  }, [sessionKey]);
  async function observe(h: Hold, key: string, alive = () => current(key)) {
    const version = ++capture.current;
    const obs = await call<Observation>("manual.observe", workspace, { holdId: h.holdId });
    if (!alive() || !latest.current.controllable || version !== capture.current) return false;
    let nextImage = "";
    if (obs.screenshotRef) {
      const ev = await call<{ item: EvidenceItem; base64: string }>("evidence.read", workspace, { evidenceId: obs.screenshotRef, raw: false });
      if (!alive() || !latest.current.controllable || version !== capture.current) return false;
      nextImage = "data:image/png;base64," + ev.base64;
    }
    setFrame({ key, observation: obs, image: nextImage });
    setReadyKey(key); setSessionError(null);
    return true;
  }
  function unavailable(key: string, error: unknown) {
    if (!current(key)) return;
    setReadyKey(""); setFrame(null);
    setSessionError({ key, message: error instanceof Error ? error.message : "会话不可用，请核对执行引擎状态" });
  }
  // Reloading a card never acquires another hold. Renew the exact surviving
  // owner first, then capture a fresh frame before enabling any input.
  useEffect(() => {
    if (!online || !hold || !eligible || pending.current === ownerKey || (readyKey === sessionKey && frame?.key === sessionKey)) return;
    const h = hold; const key = sessionKey; let disposed = false;
    const alive = () => !disposed && current(key);
    setRecoveringKey(key);
    void (async () => {
      await call("manual.renew", workspace, { holdId: h.holdId });
      if (!alive() || !latest.current.controllable) return;
      await observe(h, key, alive);
    })().catch((error) => { if (alive()) unavailable(key, error); })
      .finally(() => { if (alive()) setRecoveringKey(""); });
    return () => { disposed = true; if (current(key)) setRecoveringKey(""); };
  }, [sessionKey, online, d.fenced, d.activeInputId, hold?.state, unknownKey, pendingKey]);
  useEffect(() => {
    if (!online || !nativeReady || !hold || d.fenced || hasUnknown || !["active", "offline_hold"].includes(hold.state)) return;
    const key = sessionKey; const h = hold; let disposed = false;
    const timer = setInterval(() => {
      if (disposed || !current(key)) return;
      void call("manual.renew", workspace, { holdId: h.holdId }).catch((error) => {
        clearInterval(timer);
        if (!disposed) unavailable(key, error);
      });
    }, 10000);
    return () => { disposed = true; clearInterval(timer); };
  }, [sessionKey, online, nativeReady, d.fenced, hasUnknown, hold?.state]);
  async function action(fn: (key: string) => Promise<unknown>, message?: string) {
    const key = sessionKey;
    if (!current(key) || pending.current === ownerKey) return;
    pending.current = ownerKey; setPendingKey(ownerKey);
    try { await perform(async () => { if (current(key)) return await fn(key); }, message); }
    finally { if (pending.current === ownerKey) pending.current = ""; if (sameOwner(ownerKey)) setPendingKey(""); }
  }
  async function updateFrame() {
    if (!hold || !eligible || acting) return;
    const h = hold;
    await action(async (key) => {
      setReadyKey(""); setFrame(null);
      try {
        await call("manual.renew", workspace, { holdId: h.holdId });
        if (current(key) && latest.current.controllable) await observe(h, key);
      } catch (error) { unavailable(key, error); throw error; }
    });
  }
  async function input(operation: string, params: Record<string, unknown>) {
    if (!hold || blocked || !observation || !canInput(d, operation)) return;
    const h = hold; const observed = observation;
    await action(async (key) => {
      if (!latest.current.controllable) return;
      setReadyKey(""); setFrame(null);
      try {
        const receipt = await call<{ settlement: string }>("manual.input", workspace, {
          holdId: h.holdId, inputId: crypto.randomUUID(), operation, params, observationId: observed.obsId,
        });
        if (!sameOwner(ownerKey)) return;
        if (receipt.settlement !== "settled_ok") throw new StudioError(
          receipt.settlement.startsWith("unknown") ? "INPUT_UNCERTAIN" : "NATIVE_OPERATION_FAILED",
          "原生操作未成功完成：" + receipt.settlement,
        );
        if (!current(key)) return;
        if (recording) {
          const portable = recordStep(operation, params, observed.tree ?? []);
          if (portable === null) {
            setRecording(false);
            setRecordNotice("此操作缺少稳定选择器，或涉及敏感输入。录制已暂停，请在草稿中补充选择器/密钥引用。");
          } else setSteps((values) => [...values, portable]);
        }
        if (latest.current.controllable) await observe(h, key);
      } catch (error) {
        if (sameOwner(ownerKey)) {
          unavailable(key, error);
          if (!(error instanceof StudioError) || ["INPUT_UNCERTAIN", "INPUT_FENCED", "STUDIO_UNREACHABLE"].includes(error.code)) setUnknownKey(ownerKey);
        }
        throw error;
      }
    }, "设备回执已登记；业务结果须独立检查。");
  }
  function stop() {
    const key = sessionKey;
    if (!hold || !current(key)) return;
    setReadyKey(""); setFrame(null);
    void perform(async () => {
      if (current(key)) return await call("manual.stop", workspace, { deviceId: d.deviceId, holdId: hold.holdId });
    }, "停止请求已登记，等待原生结算。");
  }
  return (
    <article
      className={"device-card " + (state.status === "attention" ? "fenced" : "")}
      data-device-id={d.deviceId}
      data-device-state={state.status}
      data-search={(d.alias ?? "") + " " + d.model + " " + d.platform}
    >
      <div className="device-card-title">
        <div>
          <h2>{d.alias || d.model || d.deviceId.slice(-8)}</h2>
          <span className="muted">
            {d.platform} · {d.osVersion || "版本待检查"}
          </span>
        </div>
        <Badge state={state.badge}>{state.label}</Badge>
      </div>
      <p className="device-state-detail" role="status">{state.detail}{d.holdId ? " · 已占用" : ""}</p>
      <p className="device-carriers">{deviceCarriers(d)}</p>
      <div
        className={"phone-frame " + (focused ? "focused" : "")}
        tabIndex={!blocked ? 0 : -1}
        aria-label={
          (d.alias ?? d.model ?? d.platform) +
          "设备画布；按 Control Option Escape 退出焦点"
        }
        onFocus={() => setFocused(true)}
        onBlur={() => setFocused(false)}
        onKeyDown={(e) => {
          if (e.ctrlKey && e.altKey && e.key === "Escape") {
            e.preventDefault();
            e.currentTarget.blur();
            return;
          }
          if (e.metaKey && e.key === ".") {
            e.preventDefault();
            stop();
            return;
          }
          if (blocked || !focused || e.metaKey || e.ctrlKey || e.altKey) return;
          if (e.key.length === 1) {
            e.preventDefault();
            if (selected)
              void input("type", {
                selector: { nodeId: selected.nodeId },
                text: e.key,
              });
          } else if (["Enter", "Backspace", "Escape"].includes(e.key)) {
            e.preventDefault();
            void input("key", { key: e.key });
          }
        }}
        onClick={(e) => {
          if (blocked || !observation) return;
          const surface = e.currentTarget.querySelector("img,canvas");
          if (!surface) return;
          const rect = surface.getBoundingClientRect();
          const physical = observation.viewport.physicalSize as
            | number[]
            | undefined;
          if (!physical) return;
          const point = canvasPoint(e.clientX, e.clientY, rect, physical);
          if (point) void input("tap", point);
        }}
      >
        {preview && nativeReady ? (
          <Preview
            workspace={workspace}
            deviceId={d.deviceId}
            mode={preview}
            close={() => setPreview(null)}
          />
        ) : image ? (
          <img
            src={image}
            alt={`${d.alias ?? d.model}，采集于 ${date(observation?.studioEnd)}`}
          />
        ) : (
          <div className="canvas-empty">
            <span>▣</span>
            <p>
              {d.fenced
                ? "设备已隔离"
                : hold
                  ? "取一张新画面开始观察"
                  : "打开手工控制后观察"}
            </p>
            <small>按需截图 · 预览不代表回执</small>
          </div>
        )}
        {d.fenced && <div className="canvas-fence">! 后续输入已阻断</div>}
      </div>
      {focused && (
        <div className="focus-hint">
          键盘已交给画布 · ⌃⌥Esc 退出 · ⌘. 请求停止
        </div>
      )}
      <div className="capture-caption">
        {observation
          ? `新采集 #${observation.captureSeq} · ${date(observation.studioEnd)}`
          : "尚无画面"}
        <span>预览 ≠ 操作回执</span>
      </div>
      <div className="actions preview-actions">
        <button
          disabled={!online || !nativeReady || d.fenced}
          onClick={() => setPreview("screenshots")}
        >
          实时截图
        </button>
        <button
          disabled={
            !online || !nativeReady || d.fenced || d.capabilities["preview.h264"]?.status !== "available"
          }
          title="视频路径须完成设备与引擎验证；不会静默切换控制通道"
          onClick={() => setPreview("h264")}
        >
          H.264 视频
        </button>
      </div>
      <details className="device-diagnostics">
        <summary>连接诊断</summary>
        <ul className="readiness">
          {[
            ["debug", "系统调试"],
            ["program", "设备程序"],
            ["native", "原生能力"],
            ["proxy", "可选网络代理"],
          ].map(([key, title]) => (
            <li key={key}>
              <span>{title}</span>
              <span title={d.readiness[key]?.basis}>
                <Badge state={d.readiness[key]?.status ?? "unknown"} />
              </span>
            </li>
          ))}
        </ul>
        <p className="muted">设备发现：{d.presence?.basis ?? "尚未确认"} · {date(d.presence?.checkedAt)}</p>
        <p className="muted">执行连接：{d.control?.basis ?? "尚未接入"} · {date(d.control?.checkedAt)}</p>
        <p className="muted">代理与证书仅用于抓包和 Mock，不影响纯界面测试。</p>
      </details>
      <div className="actions device-actions">
        {hold ? (
          <>
            <button
              disabled={!online || !eligible || acting}
              onClick={() => void updateFrame()}
            >
              更新画面
            </button>
            <button
              disabled={!online || acting}
              onClick={() => void action(async (key) => {
                await call("manual.close", workspace, { holdId: hold.holdId });
                if (current(key)) { setFrame(null); setReadyKey(""); }
              })}
            >
              结束控制
            </button>
            <button
              className="danger"
              disabled={!online}
              onClick={stop}
            >
              ■ 停止
            </button>
          </>
        ) : (
          <button
            className="primary"
            disabled={!online || !nativeReady || d.fenced || !!d.holdId || acting}
            onClick={() => void action(async () => {
              await call<Hold>("manual.open", workspace, { deviceId: d.deviceId });
            })}
          >
            手工控制
          </button>
        )}
        {(d.fenced || hold?.state === "needs_attention" || hasUnknown) && (
          <button className="attention-button" onClick={attention}>
            处理未确认操作
          </button>
        )}
        <button disabled={!online} onClick={() => setSetup(!setup)}>
          准备步骤
        </button>
      </div>
      {hold && <div className="manual-session" role="status" data-hold-id={hold.holdId}>
        {d.fenced || hold.state === "needs_attention" || hasUnknown
          ? "原手工会话已保留，后续输入已阻断"
          : !nativeReady ? "控制连接当前不可用；原手工会话已保留"
          : d.activeInputId ? "原生操作尚未结算，暂不接收新输入"
          : recoveringKey === sessionKey ? "正在恢复现有手工会话…"
          : readyKey === sessionKey ? "手工会话已连接 · 续约正常" : "原手工会话已保留，请更新画面后继续"}
        {sessionError?.key === sessionKey && <p className="warning-text">{sessionError.message}</p>}
      </div>}
      {hold && (
        <details>
          <summary>元素树与录制</summary>
          {recordNotice && (
            <p className="warning-text" role="status">
              {recordNotice}
            </p>
          )}
          <ul className="tree-list">
            {flatten(observation?.tree ?? []).map((n) => (
              <li key={n.nodeId}>
                <button
                  className={selected?.nodeId === n.nodeId ? "selected" : ""}
                  onClick={() => setSelected(n)}
                >
                  {n.id || n.class || n.nodeId}{" "}
                  {n.sensitive ? "[敏感控件]" : n.text}
                </button>
              </li>
            ))}
          </ul>
          <button
            aria-pressed={recording}
            disabled={blocked}
            onClick={() => setRecording(!recording)}
          >
            {recording ? "■ 停止录制" : "● 录制操作"}
          </button>
          <button
            disabled={!steps.length || !online}
            onClick={() =>
              void perform(async () => {
                const source =
                  "case: 录制草稿\nrequires: {}\nsteps:\n" +
                  steps.map((s) => "  - " + JSON.stringify(s)).join("\n") +
                  "\n";
                await call("case.save", workspace, {
                  title: "录制草稿",
                  sourceKind: "flow",
                  source,
                });
                if (current(sessionKey)) onDraft();
              }, "录制仅生成草稿；请补充检查项。")
            }
          >
            保存草稿（{steps.length}）
          </button>
        </details>
      )}
      {setup && (
        <div className="preparation">
          <h3>接入 {d.platform}</h3>
          <DevicePreparation device={d} preparation={preparation} workspace={workspace} online={online} perform={perform} />
          <ol>
            {(d.platform === "ios"
              ? [
                  "开启开发者模式并信任这台电脑",
                  "选择自己的 Apple Team，构建并安装 Runner",
                  "验证设备程序和原生操作",
                  "需要无线使用时启用 Xcode 网络连接",
                ]
              : d.platform === "harmony"
                ? [
                    "完成 hdc 调试授权",
                    "使用自己的证书与 profile 签名 HAP",
                    "安装测试程序并验证 UiTest",
                    "需要无线使用时连接 hdc 网络调试",
                  ]
                : [
                    "完成 USB 调试授权",
                    "安装 Vilox Mobile，并启动设备程序",
                    "验证原生能力后配对无线调试",
                    "需要无线使用时验证拔线运行",
                  ]
            ).map((step) => (
              <li key={step}>{step}</li>
            ))}
          </ol>
          <form
            onSubmit={(e) => {
              e.preventDefault();
              const f = new FormData(e.currentTarget);
              const teamId = String(f.get("teamId") ?? "").trim();
              void perform(
                () =>
                  call("device.prepare", workspace, {
                    deviceId: d.deviceId,
                    artifact: String(f.get("artifact") ?? "").trim(),
                    ...(d.platform === "harmony" ? {testArtifact: f.get("testArtifact")} : {}),
                    ...(teamId ? {teamId} : {}),
                    transport: "usb",
                    ...(d.platform === "ios"
                      ? {
                          ...(f.get("endpoint") ? { endpoint: String(f.get("endpoint")) } : {}),
                        }
                      : {}),
                  }),
                "准备结果已登记。",
              );
            }}
          >
            <label>
              设备程序产物
              <input name="artifact" required placeholder="选择已构建的本机产物路径" />
            </label>
            {d.platform === "harmony" && <label>签名测试 HAP 产物<input name="testArtifact" required placeholder="entry-ohosTest-signed.hap" /></label>}
            {d.platform === "ios" && (
              <details>
                <summary>高级连接设置</summary>
                <p className="muted">默认通过系统开发工具识别此设备的连接地址。</p>
                <label>已核对的执行端点<input name="endpoint" type="url" placeholder="https://[设备地址]:37191" /></label>
              </details>
            )}
            {d.platform === "ios" && (
              <label>
                Apple Team ID
                <input name="teamId" />
              </label>
            )}
            <button disabled={!online || !!d.holdId || (!!d.preparationId && !preparationClosed) || (d.fenced && !preparationClosed)}>
              准备此设备
            </button>
          </form>
          <form onSubmit={(event) => {
            event.preventDefault();
            const form = new FormData(event.currentTarget);
            void perform(() => call("device.qualify", workspace, {
              deviceId: d.deviceId,
              ...(form.get("fixtureArtifact") ? { fixtureArtifact: form.get("fixtureArtifact") } : {}),
            }), "本设备的原生校准已通过；无线、代理、本地停止和重置继续分别验证。");
          }}>
            <p className="muted">校准会启动 Vilox 校准 App，检查点击、手势、输入、重复命令和停止结算，再开放已通过的操作。不会操作当前项目的业务 App。</p>
            <label>校准 App 产物（已安装可留空）<input name="fixtureArtifact" placeholder="APK、HAP 或签名 IPA 的路径" /></label>
            <button disabled={!online || !!d.holdId || d.fenced || d.readiness.program?.status !== "ready"}>验证本设备的原生操作</button>
          </form>
          <details>
            <summary>切换到无线调试通道</summary>
            {d.platform === "ios" ? (
              <p className="muted">
                在 Xcode 中启用此设备的网络连接，再拔线验证 Runner
                和原生通道。
              </p>
            ) : (
              <form
                onSubmit={(event) => {
                  event.preventDefault();
                  const form = new FormData(event.currentTarget);
                  void perform(
                    () =>
                      call("device.connectWireless", workspace, {
                        deviceId: d.deviceId,
                        address: form.get("address"),
                        ...(d.platform === "android" && form.get("pairAddress")
                          ? {
                              pairAddress: form.get("pairAddress"),
                              pairCode: form.get("pairCode"),
                            }
                          : {}),
                      }),
                    "已核对网络调试与原生身份；拔线验证仍须另行完成。",
                  );
                }}
              >
                <label>
                  设备无线调试地址
                  <input
                    name="address"
                    required
                    placeholder="手机 IP:调试端口"
                  />
                </label>
                {d.platform === "android" && (
                  <>
                    <label>
                      Android 无线配对地址（需要配对时）
                      <input
                        name="pairAddress"
                        placeholder="手机 IP:配对端口"
                      />
                    </label>
                    <label>
                      临时配对码
                      <input
                        name="pairCode"
                        type="password"
                        autoComplete="off"
                      />
                    </label>
                  </>
                )}
                <button disabled={!online || !!d.holdId || d.fenced}>
                  连接并核对身份
                </button>
              </form>
            )}
          </details>
          <p className="muted">
            连接后即可观察与运行任务；抓包和 Mock 按需启用。
            重启和账号变更不会隐式执行。
          </p>
        </div>
      )}
    </article>
  );
}
function recordStep(
  operation: string,
  params: Record<string, unknown>,
  nodes: UINode[],
): unknown | null {
  if (operation === "launch" || operation === "terminate") return operation;
  if (operation === "key") return { key: params.key };
  if (operation === "swipe" || operation === "gesture")
    return { [operation]: params };
  const flat = flatten(nodes);
  let node: UINode | undefined;
  const selector = params.selector as Record<string, string> | undefined;
  if (selector?.nodeId)
    node = flat.find((item) => item.nodeId === selector.nodeId);
  else if (selector?.id) node = flat.find((item) => item.id === selector.id);
  else if (typeof params.x === "number" && typeof params.y === "number") {
    node = flat
      .filter(
        (item) =>
          item.enabled &&
          item.clickable &&
          item.bounds.length === 4 &&
          Number(params.x) >= item.bounds[0] &&
          Number(params.x) <= item.bounds[2] &&
          Number(params.y) >= item.bounds[1] &&
          Number(params.y) <= item.bounds[3],
      )
      .sort(
        (a, b) =>
          (a.bounds[2] - a.bounds[0]) * (a.bounds[3] - a.bounds[1]) -
          (b.bounds[2] - b.bounds[0]) * (b.bounds[3] - b.bounds[1]),
      )[0];
  }
  if (!node) return null;
  const target = node.id
    ? { id: node.id }
    : node.text &&
        !node.sensitive &&
        flat.filter((item) => item.text === node?.text).length === 1
      ? { text: node.text }
      : null;
  if (!target) return null;
  if (operation === "tap") return { tap: target };
  if (operation === "type") {
    if (node.sensitive || typeof params.text !== "string") return null;
    return { type: { selector: target, value: params.text } };
  }
  return null;
}
function flatten(nodes: UINode[]): UINode[] {
  return nodes.flatMap((n) => [n, ...flatten(n.children ?? [])]);
}
