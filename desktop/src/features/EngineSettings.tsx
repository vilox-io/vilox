import { useEffect, useRef, useState } from "react";
import { Boxes, Cpu, RefreshCw, Square } from "lucide-react";
import { call } from "../bridge";
import { Banner, Button, Dialog, EmptyState, StatusDot, Table } from "../ui";

export interface EngineStatus {
  runtimeId: string;
  phase: string;
  shutdownId?: string;
  reason?: string;
  resources: Array<{ kind: string; id: string; workspaceId?: string }>;
  inFlight: number;
}
type Invoke = typeof call;

function status(value: EngineStatus, expected?: string) {
  const validResources = (resources: EngineStatus["resources"]) =>
    Array.isArray(resources) &&
    resources.every(
      (resource) =>
        resource &&
        typeof resource.kind === "string" &&
        !!resource.kind &&
        typeof resource.id === "string" &&
        !!resource.id &&
        (resource.workspaceId === undefined ||
          typeof resource.workspaceId === "string"),
    );
  if (
    !value ||
    !value.runtimeId ||
    (expected && value.runtimeId !== expected) ||
    !["ready", "closing", "stopped"].includes(value.phase) ||
    !validResources(value.resources) ||
    !Number.isSafeInteger(value.inFlight) ||
    value.inFlight < 0
  )
    throw new Error("引擎实例或状态无效，请重新查询。");
  return value;
}

export function createEngineSettings(invoke: Invoke = call) {
  let selected: EngineStatus | undefined;
  return {
    async read() {
      const value = status(await invoke("engine.status", "", {}));
      selected = value;
      return value;
    },
    async stop(drain: boolean) {
      if (!selected) throw new Error("请先查询要停止的引擎。");
      const value = status(
        await invoke("engine.stop", "", {
          expectedRuntimeId: selected.runtimeId,
          drain,
        }),
        selected.runtimeId,
      );
      selected = value;
      return value;
    },
  };
}

export function EngineSettings({ online }: { online: boolean }) {
  const native =
    typeof window !== "undefined" && "__TAURI_INTERNALS__" in window;
  const controller = useRef(createEngineSettings(call));
  const generation = useRef(0);
  const [value, setValue] = useState<EngineStatus>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [ending, setEnding] = useState(false);
  useEffect(
    () => () => {
      generation.current++;
    },
    [],
  );
  async function perform(action: () => Promise<EngineStatus>) {
    const own = ++generation.current;
    setBusy(true);
    setError("");
    try {
      const result = await action();
      if (own === generation.current) setValue(result);
    } catch (failure) {
      if (own === generation.current)
        setError(failure instanceof Error ? failure.message : "引擎请求失败。");
    } finally {
      if (own === generation.current) setBusy(false);
    }
  }
  const phaseLabel =
    value?.phase === "ready"
      ? "运行中"
      : value?.phase === "closing"
        ? "停止中"
        : "空闲";
  const phaseTone =
    value?.phase === "ready"
      ? "ok"
      : value?.phase === "closing"
        ? "warn"
        : "muted";
  const stopped =
    !online || busy || value?.phase === "closing" || value?.phase === "stopped";
  return (
    <div className="settings-engine" aria-label="引擎生命周期">
      <div className="settings-toolbar">
        <StatusDot
          tone={online ? "ok" : "err"}
          label={online ? "已连接" : "未连接"}
        />
        <Button
          variant="secondary"
          size="sm"
          icon={<RefreshCw size={16} strokeWidth={1.75} />}
          disabled={busy || (!online && !native)}
          onClick={() => void perform(() => controller.current.read())}
        >
          刷新
        </Button>
      </div>
      {!online && (
        <Banner tone="warn">引擎未连接，连接后可查询本机服务。</Banner>
      )}
      {!value ? (
        <EmptyState
          icon={<Cpu size={32} strokeWidth={1.75} />}
          title="尚未读取引擎状态"
          description="刷新后读取当前实例、资源和在途请求。"
          action={
            <Button
              variant="secondary"
              onClick={() => void perform(() => controller.current.read())}
              disabled={busy || (!online && !native)}
            >
              读取状态
            </Button>
          }
        />
      ) : (
        <>
          <section className="settings-section">
            <h3>状态</h3>
            <div className="settings-engine-summary">
              <div>
                <span>实例</span>
                <code>{value.runtimeId}</code>
              </div>
              <div>
                <span>状态</span>
                <StatusDot tone={phaseTone} label={phaseLabel} />
              </div>
              <div>
                <span>在途请求</span>
                <strong>{value.inFlight}</strong>
              </div>
              {value.shutdownId && (
                <div>
                  <span>停止任务</span>
                  <code>{value.shutdownId}</code>
                </div>
              )}
            </div>
            {value.reason && <p className="settings-note">{value.reason}</p>}
          </section>
          <section className="settings-section">
            <h3>资源</h3>
            {value.resources.length ? (
              <Table
                columns={[
                  { key: "kind", label: "类型", width: 160 },
                  { key: "id", label: "标识" },
                  { key: "workspaceId", label: "项目" },
                ]}
                rows={value.resources}
              />
            ) : (
              <EmptyState
                icon={<Boxes size={32} strokeWidth={1.75} />}
                title="没有占用中的资源"
                description="引擎当前没有受管会话。"
              />
            )}
          </section>
          <section className="settings-section">
            <h3>生命周期</h3>
            <div className="settings-actions">
              <Button
                variant="secondary"
                icon={<Square size={16} strokeWidth={1.75} />}
                disabled={stopped}
                onClick={() =>
                  void perform(() => controller.current.stop(false))
                }
              >
                停止空闲引擎
              </Button>
              <Button
                variant="danger"
                icon={<Square size={16} strokeWidth={1.75} />}
                disabled={stopped}
                onClick={() => setEnding(true)}
              >
                结束工作并停止
              </Button>
            </div>
            <p className="settings-note">
              结束工作会取消当前测试并关闭受管会话。
            </p>
          </section>
        </>
      )}
      {error && <Banner tone="err">{error}</Banner>}
      <Dialog
        open={ending}
        onClose={() => setEnding(false)}
        title="结束引擎中的工作"
        footer={
          <>
            <Button variant="secondary" onClick={() => setEnding(false)}>
              取消
            </Button>
            <Button
              variant="danger"
              onClick={() => {
                setEnding(false);
                void perform(() => controller.current.stop(true));
              }}
            >
              确认结束
            </Button>
          </>
        }
      >
        <p>将取消当前测试并关闭所有受管会话，包括独立抓包。</p>
      </Dialog>
    </div>
  );
}
