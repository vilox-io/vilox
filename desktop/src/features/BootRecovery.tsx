import { useEffect, useMemo, useRef, useState } from "react";
import type { Device } from "../generated/protocol";
import type { Perform } from "../types";
import { call } from "../bridge";

type RecoveryProduct = {
  path: string;
  hash?: string;
  link?: string;
  mode: number;
  directory: boolean;
};
type RecoveryMaterial = {
  artifact: string;
  artifactHash: string;
  testArtifact?: string;
  testArtifactHash?: string;
  products: RecoveryProduct[];
  runnerHash: string;
  teamId?: string;
  frozenArtifact?: string;
  frozenHash?: string;
  frozenTestArtifact?: string;
  frozenTestHash?: string;
  frozenProducts?: RecoveryProduct[];
};
type RuntimePlan = {
  subject: "native_inputs" | "preparation";
  roundId: string;
  previousRounds: string[];
  sourcePreparation: { preparationId: string };
  newPreparationId?: string;
  intentId: string;
  workspaceId: string;
  deviceId: string;
  stage: string;
  status: string;
  errorCode?: string;
  oldDevice: { deviceId: string; platform: Device["platform"]; kind: string };
  inputs: { inputId: string; payloadHash: string }[];
  material: RecoveryMaterial;
};
type RecoveryContext = {
  subject: RuntimePlan["subject"];
  preparationId?: string;
  ownerIdentity?: string;
  workspace: string;
  deviceId: string;
  platform: Device["platform"];
  online: boolean;
};
type RecoveryView = { plan?: RuntimePlan; busy: boolean; error: string };
type Invoke = <T>(
  method: string,
  workspace: string,
  params: Record<string, unknown>,
) => Promise<T>;

const materialHash = (value: unknown): value is string =>
  typeof value === "string" && /^[a-f0-9]{64}$/.test(value);
const absoluteCandidate = (value: unknown): value is string =>
  typeof value === "string" && value.startsWith("/") && !/[\0\r\n]/.test(value);
function validProducts(value: RecoveryProduct[]) {
  return (
    Array.isArray(value) &&
    value.length > 0 &&
    new Set(value.map((entry) => entry?.path)).size === value.length &&
    value.every(
      (entry) =>
        entry &&
        typeof entry.path === "string" &&
        entry.path.length > 0 &&
        Number.isInteger(entry.mode) &&
        entry.mode >= 0 &&
        entry.mode <= 0o777 &&
        typeof entry.directory === "boolean" &&
        (entry.hash === undefined || materialHash(entry.hash)) &&
        (entry.link === undefined ||
          (typeof entry.link === "string" && entry.link.length > 0)) &&
        (entry.directory || entry.link || materialHash(entry.hash)),
    )
  );
}
const productIdentity = (value: RecoveryProduct[]) =>
  value.map((entry) => [
    entry.path,
    entry.hash ?? "",
    entry.link ?? "",
    entry.mode,
    entry.directory,
  ]);
const sourceMaterial = (value: RecoveryMaterial) =>
  JSON.stringify([
    value.artifact,
    value.artifactHash,
    value.testArtifact ?? "",
    value.testArtifactHash ?? "",
    productIdentity(value.products),
    value.runnerHash,
    value.teamId ?? "",
  ]);
const frozenMaterial = (value: RecoveryMaterial) =>
  JSON.stringify([
    value.frozenArtifact ?? "",
    value.frozenHash ?? "",
    value.frozenTestArtifact ?? "",
    value.frozenTestHash ?? "",
    value.frozenProducts ? productIdentity(value.frozenProducts) : [],
  ]);
function validMaterial(value: RecoveryMaterial, platform: Device["platform"]) {
  if (
    !value ||
    !absoluteCandidate(value.artifact) ||
    !materialHash(value.artifactHash) ||
    !materialHash(value.runnerHash) ||
    !validProducts(value.products) ||
    (value.testArtifact !== undefined &&
      !absoluteCandidate(value.testArtifact)) ||
    (value.testArtifactHash !== undefined &&
      !materialHash(value.testArtifactHash)) ||
    (value.frozenTestArtifact !== undefined &&
      !absoluteCandidate(value.frozenTestArtifact)) ||
    (value.frozenTestHash !== undefined &&
      !materialHash(value.frozenTestHash)) ||
    (value.teamId !== undefined && typeof value.teamId !== "string")
  )
    return false;
  if (platform === "harmony") {
    if (
      !absoluteCandidate(value.testArtifact) ||
      value.testArtifact === value.artifact ||
      !materialHash(value.testArtifactHash) ||
      value.teamId ||
      value.products.length !== 2 ||
      value.products[0].path !== "artifact.hap" ||
      value.products[0].hash !== value.artifactHash ||
      value.products[1].path !== "test-artifact.hap" ||
      value.products[1].hash !== value.testArtifactHash ||
      value.runnerHash !== value.testArtifactHash
    )
      return false;
  } else if (platform !== "ios" || value.testArtifact || value.testArtifactHash)
    return false;
  const hasFrozen = [
    value.frozenArtifact,
    value.frozenHash,
    value.frozenTestArtifact,
    value.frozenTestHash,
    value.frozenProducts,
  ].some((item) => item !== undefined);
  if (!hasFrozen) return true;
  if (
    !absoluteCandidate(value.frozenArtifact) ||
    !materialHash(value.frozenHash) ||
    !value.frozenProducts ||
    !validProducts(value.frozenProducts)
  )
    return false;
  return platform === "harmony"
    ? absoluteCandidate(value.frozenTestArtifact) &&
        value.frozenTestArtifact !== value.frozenArtifact &&
        value.frozenHash === value.artifactHash &&
        value.frozenTestHash === value.testArtifactHash &&
        JSON.stringify(productIdentity(value.frozenProducts)) ===
          JSON.stringify(productIdentity(value.products))
    : !value.frozenTestArtifact && !value.frozenTestHash;
}

// Local view state only. Engine owns the durable intent, dispatch and proof.
export function createRuntimeRecovery(
  context: () => RecoveryContext,
  notify: (view: RecoveryView) => void,
  invoke: Invoke = call,
  confirm: (message: string) => boolean = (message) => window.confirm(message),
) {
  let revision = 0;
  let view: RecoveryView = { busy: false, error: "" };
  const update = (value: RecoveryView) => {
    view = value;
    notify(value);
  };
  const scope = () => JSON.stringify(context());
  function invalidate() {
    revision++;
    view = { busy: false, error: "" };
  }
  function reset() {
    invalidate();
    notify(view);
  }
  function validate(
    value: RuntimePlan,
    owner: RecoveryContext,
    previous?: RuntimePlan,
  ) {
    if (
      !value ||
      !/^runtime_recovery_[a-f0-9]{32}$/.test(value.intentId) ||
      !/^runtime_round_[a-f0-9]{32}$/.test(value.roundId) ||
      value.subject !== owner.subject ||
      !["native_inputs", "preparation"].includes(value.subject) ||
      !Array.isArray(value.previousRounds) ||
      value.previousRounds.some(
        (id) => !/^runtime_round_[a-f0-9]{32}$/.test(id),
      ) ||
      new Set(value.previousRounds).size !== value.previousRounds.length ||
      !value.sourcePreparation?.preparationId ||
      value.workspaceId !== owner.workspace ||
      value.deviceId !== owner.deviceId ||
      value.oldDevice?.deviceId !== owner.deviceId ||
      value.oldDevice.platform !== owner.platform ||
      value.oldDevice.kind !== "simulator" ||
      typeof value.stage !== "string" ||
      typeof value.status !== "string" ||
      !validMaterial(value.material, owner.platform) ||
      !Array.isArray(value.inputs) ||
      (value.subject === "native_inputs"
        ? !value.inputs.length
        : value.inputs.length !== 0 || owner.platform !== "harmony") ||
      value.inputs.some(
        (input) =>
          typeof input.inputId !== "string" ||
          !input.inputId ||
          typeof input.payloadHash !== "string" ||
          !input.payloadHash,
      ) ||
      (previous &&
        (previous.intentId !== value.intentId ||
          previous.roundId !== value.roundId ||
          previous.subject !== value.subject ||
          previous.sourcePreparation.preparationId !==
            value.sourcePreparation.preparationId ||
          JSON.stringify(previous.previousRounds) !==
            JSON.stringify(value.previousRounds) ||
          JSON.stringify(previous.inputs) !== JSON.stringify(value.inputs) ||
          sourceMaterial(previous.material) !==
            sourceMaterial(value.material) ||
          (previous.material.frozenArtifact &&
            frozenMaterial(previous.material) !==
              frozenMaterial(value.material))))
    )
      throw new Error("恢复计划与当前设备或工作区不匹配");
    return structuredClone(value);
  }
  async function plan(artifact: string, teamId: string, testArtifact = "") {
    if (view.busy || !context().online) return;
    const owner = { ...context() },
      selected = scope(),
      request = ++revision;
    const current = () =>
      request === revision && selected === scope() && context().online;
    update({ busy: true, error: "" });
    try {
      if (
        !absoluteCandidate(artifact) ||
        (owner.platform !== "ios" && owner.platform !== "harmony") ||
        (owner.platform === "harmony" &&
          (!absoluteCandidate(testArtifact) ||
            artifact === testArtifact ||
            teamId)) ||
        (owner.platform === "ios" && testArtifact)
      )
        throw new Error(
          "请选择当前平台的完整候选绝对路径；鸿蒙需要不同的主程序与测试 HAP",
        );
      const value = await invoke<RuntimePlan>(
        "input.planRuntimeRecovery",
        owner.workspace,
        {
          deviceId: owner.deviceId,
          subject: owner.subject,
          ...(owner.subject === "preparation"
            ? { preparationId: owner.preparationId }
            : {}),
          artifact,
          ...(teamId ? { teamId } : {}),
          ...(testArtifact ? { testArtifact } : {}),
        },
      );
      if (!current()) return;
      const checked = validate(value, owner);
      if (
        checked.material.artifact !== artifact ||
        (checked.material.testArtifact ?? "") !== testArtifact ||
        (checked.material.teamId ?? "") !== teamId
      )
        throw new Error(
          "已保存恢复计划的候选材料与本次选择不匹配，请核对原计划材料",
        );
      update({ plan: checked, busy: false, error: "" });
      return checked;
    } catch (error) {
      if (!current()) return;
      update({
        busy: false,
        error: error instanceof Error ? error.message : "无法读取恢复计划",
      });
      throw error;
    }
  }
  async function recover() {
    if (
      view.busy ||
      !view.plan ||
      !context().online ||
      ["completed", "cancelled"].includes(view.plan.status)
    )
      return;
    const owner = { ...context() },
      selected = scope(),
      original = view.plan;
    validate(original, owner);
    if (
      !confirm(
        `此恢复流程将关闭旧执行源，正常停止并重新启动模拟器 ${owner.deviceId}，保留模拟器数据，再接入已核对的候选程序。已登记但结果不明的重启命令只核对，不会重放。\n计划：${original.intentId}\n当前阶段：${original.stage}\n主候选：${original.material.artifact}\n${original.material.testArtifact ? `测试候选：${original.material.testArtifact}\n` : ""}${original.subject === "preparation" ? `接入 ${original.sourcePreparation.preparationId} 的安装结果仍未知，不会改为成功。` : `${original.inputs.length} 条原操作结果仍未知，不会重放。`}是否执行或核对这个已保存的恢复计划？`,
      )
    ) {
      reset();
      return;
    }
    if (selected !== scope() || !context().online) {
      reset();
      return;
    }
    const request = ++revision;
    const current = () =>
      request === revision && selected === scope() && context().online;
    update({ plan: original, busy: true, error: "" });
    try {
      const result = await invoke<RuntimePlan>(
        "input.recoverRuntime",
        owner.workspace,
        { intentId: original.intentId, roundId: original.roundId },
      );
      if (!current()) return;
      const checked = validate(result, owner, original);
      update({ plan: checked, busy: false, error: "" });
      return checked;
    } catch (error) {
      if (!current()) return;
      let saved = original;
      // Read the persisted stage once. This never retries recover/reset.
      try {
        const result = await invoke<RuntimePlan>(
          "input.planRuntimeRecovery",
          owner.workspace,
          {
            deviceId: owner.deviceId,
            subject: original.subject,
            roundId: original.roundId,
            ...(original.subject === "preparation"
              ? { preparationId: original.sourcePreparation.preparationId }
              : {}),
            artifact: original.material.artifact,
            ...(original.material.testArtifact
              ? { testArtifact: original.material.testArtifact }
              : {}),
            ...(original.material.teamId
              ? { teamId: original.material.teamId }
              : {}),
          },
        );
        if (!current()) return;
        saved = validate(result, owner, original);
      } catch {
        /* Keep the last known plan when even the status read is offline. */
      }
      if (!current()) return;
      update({
        plan: saved,
        busy: false,
        error: error instanceof Error ? error.message : "恢复未完成",
      });
      throw error;
    }
  }

  async function replan() {
    if (view.busy || !view.plan || !context().online) return;
    const original = view.plan,
      owner = { ...context() },
      selected = scope();
    validate(original, owner);
    if (
      original.stage !== "preparing" ||
      original.status !== "needs_attention" ||
      !owner.preparationId
    )
      throw new Error("没有可重新规划的失败接入");
    const request = ++revision,
      current = () =>
        request === revision && selected === scope() && context().online;
    update({ plan: original, busy: true, error: "" });
    try {
      const result = await invoke<RuntimePlan>(
        "input.planRuntimeRecovery",
        owner.workspace,
        {
          deviceId: owner.deviceId,
          subject: original.subject,
          roundId: original.roundId,
          retryPreparationId: owner.preparationId,
          ...(original.subject === "preparation"
            ? { preparationId: original.sourcePreparation.preparationId }
            : {}),
          artifact: original.material.artifact,
          ...(original.material.testArtifact
            ? { testArtifact: original.material.testArtifact }
            : {}),
          ...(original.material.teamId
            ? { teamId: original.material.teamId }
            : {}),
        },
      );
      if (!current()) return;
      const checked = validate(result, owner);
      if (
        checked.intentId !== original.intentId ||
        checked.roundId === original.roundId ||
        checked.sourcePreparation.preparationId !== owner.preparationId ||
        JSON.stringify(checked.inputs) !== JSON.stringify(original.inputs) ||
        JSON.stringify(checked.previousRounds) !==
          JSON.stringify([...original.previousRounds, original.roundId]) ||
        checked.material.artifact !== original.material.artifact ||
        checked.material.testArtifact !== original.material.testArtifact ||
        checked.material.teamId !== original.material.teamId
      )
        throw new Error("新恢复轮次与失败接入不匹配");
      update({ plan: checked, busy: false, error: "" });
      return checked;
    } catch (error) {
      if (!current()) return;
      update({
        plan: original,
        busy: false,
        error: error instanceof Error ? error.message : "无法重新规划",
      });
      throw error;
    }
  }
  async function cancelPlan() {
    if (view.busy || !view.plan || !context().online) return;
    const original = view.plan,
      owner = { ...context() },
      selected = scope();
    validate(original, owner);
    if (original.stage !== "planned" || original.previousRounds.length)
      throw new Error("只能取消尚未执行的恢复计划");
    if (
      !confirm(
        `取消尚未执行的计划 ${original.intentId} / ${original.roundId}？设备、占用和未知结果将保持不变。`,
      )
    )
      return;
    if (selected !== scope() || !context().online) {
      reset();
      return;
    }
    const request = ++revision,
      current = () =>
        request === revision && selected === scope() && context().online;
    update({ plan: original, busy: true, error: "" });
    try {
      const result = await invoke<RuntimePlan>(
        "input.cancelRuntimeRecoveryPlan",
        owner.workspace,
        { intentId: original.intentId, roundId: original.roundId },
      );
      if (!current()) return;
      const checked = validate(result, owner, original);
      if (checked.stage !== "cancelled" || checked.status !== "cancelled")
        throw new Error("取消结果未核实");
      update({ plan: checked, busy: false, error: "" });
      return checked;
    } catch (error) {
      if (!current()) return;
      update({
        plan: original,
        busy: false,
        error: error instanceof Error ? error.message : "无法取消计划",
      });
      throw error;
    }
  }
  return { plan, recover, replan, cancelPlan, reset, invalidate };
}

const runtimeStages: Record<string, string> = {
  planned: "计划已保存，尚未执行",
  closing_producers: "核对旧执行源的关闭状态",
  producers_closed: "旧执行源已关闭",
  shutdown_dispatching: "关闭命令已登记，等待核验",
  shutdown_confirmed: "模拟器已关闭",
  boot_dispatching: "启动命令已登记，等待核验",
  boot_confirmed: "新运行实例已核验",
  boundary_observed: "新服务已发布，核对旧资源退役证明",
  boundary_confirmed: "旧执行源退役已核验",
  cancelled: "未执行的计划已取消",
  preparing: "核对新执行器连接",
  completed: "恢复已完成",
};
export function RuntimeRecoveryDetails({
  plan,
  error,
}: {
  plan: RuntimePlan;
  error: string;
}) {
  return (
    <section aria-label="已保存的模拟器恢复计划">
      <p>
        设备：<code>{plan.deviceId}</code>
      </p>
      <p>
        计划：<code>{plan.intentId}</code> · 轮次：<code>{plan.roundId}</code>
      </p>
      <p>
        阶段：{runtimeStages[plan.stage] ?? plan.stage}（
        <code>{plan.stage}</code>）
      </p>
      <p>
        状态：
        {plan.status === "needs_attention"
          ? "需要核对，设备仍保持隔离"
          : plan.status === "completed"
            ? "已完成"
            : "等待执行或核对"}
      </p>
      <p>
        主候选：<code>{plan.material.artifact}</code> · SHA-256{" "}
        <code>{plan.material.artifactHash}</code>
      </p>
      {plan.material.testArtifact && (
        <p>
          测试候选：<code>{plan.material.testArtifact}</code> · SHA-256{" "}
          <code>{plan.material.testArtifactHash}</code>
        </p>
      )}
      <p>
        执行器 SHA-256：<code>{plan.material.runnerHash}</code> · 已核对{" "}
        {plan.material.products.length} 项产物
      </p>
      {plan.material.teamId && (
        <p>
          Apple Team ID：<code>{plan.material.teamId}</code>
        </p>
      )}
      {plan.material.frozenArtifact && (
        <p>
          已冻结主候选：<code>{plan.material.frozenArtifact}</code> · SHA-256{" "}
          <code>{plan.material.frozenHash}</code>
        </p>
      )}
      {plan.material.frozenTestArtifact && (
        <p>
          已冻结测试候选：<code>{plan.material.frozenTestArtifact}</code> ·
          SHA-256 <code>{plan.material.frozenTestHash}</code>
        </p>
      )}
      {plan.errorCode && (
        <p>
          已保存的错误：<code>{plan.errorCode}</code>
        </p>
      )}
      <p>
        {plan.subject === "preparation"
          ? `接入 ${plan.sourcePreparation.preparationId} 的原安装结果仍未知；恢复只证明旧安装执行源退役，不会将它改为成功。`
          : "以下原操作的结果仍未知；恢复只终止其执行源并释放占用，不会将它们改为成功："}
      </p>
      <ul>
        {plan.inputs.map((input) => (
          <li key={input.inputId}>
            <code>{input.inputId}</code> · 内容哈希{" "}
            <code>{input.payloadHash}</code>
          </li>
        ))}
      </ul>
      {error && <p role="alert">{error}</p>}
    </section>
  );
}

function SimulatorRecovery({
  device,
  workspace,
  online,
  perform,
}: {
  device: Device;
  workspace: string;
  online: boolean;
  perform: Perform;
}) {
  const [view, setView] = useState<RecoveryView>({ busy: false, error: "" });
  const selected = useRef<RecoveryContext>({
    workspace,
    subject: device.holdId ? "native_inputs" : "preparation",
    preparationId: device.preparationId,
    ownerIdentity: JSON.stringify([
      device.preparationId,
      device.holdId,
      device.epoch,
      device.providerInstance,
      device.controllerBinding,
      device.journalInstanceId,
      device.connectionGeneration,
    ]),
    deviceId: device.deviceId,
    platform: device.platform,
    online,
  });
  selected.current = {
    workspace,
    subject: device.holdId ? "native_inputs" : "preparation",
    preparationId: device.preparationId,
    ownerIdentity: JSON.stringify([
      device.preparationId,
      device.holdId,
      device.epoch,
      device.providerInstance,
      device.controllerBinding,
      device.journalInstanceId,
      device.connectionGeneration,
    ]),
    deviceId: device.deviceId,
    platform: device.platform,
    online,
  };
  const recovery = useMemo(
    () => createRuntimeRecovery(() => selected.current, setView),
    [],
  );
  useEffect(() => {
    recovery.reset();
    return recovery.invalidate;
  }, [
    recovery,
    workspace,
    device.deviceId,
    device.platform,
    device.preparationId,
    device.holdId,
    device.epoch,
    device.providerInstance,
    device.controllerBinding,
    device.journalInstanceId,
    device.connectionGeneration,
    online,
  ]);
  const plan =
    online &&
    view.plan?.workspaceId === workspace &&
    view.plan.deviceId === device.deviceId &&
    view.plan.oldDevice.platform === device.platform
      ? view.plan
      : undefined;
  return (
    <div className="recovery-option">
      <b>
        2　恢复此{device.platform === "ios" ? " iOS " : "鸿蒙"}模拟器的运行实例
      </b>
      <p>
        先生成并查看恢复计划。确认执行后将关闭旧执行源，正常停止并重新启动这台模拟器，保留模拟器数据，再接入已核对的候选程序。原未知操作不会重放。
      </p>
      <form
        onSubmit={(event) => {
          event.preventDefault();
          const form = new FormData(event.currentTarget);
          void perform(() =>
            recovery.plan(
              String(form.get("artifact") ?? "").trim(),
              String(form.get("teamId") ?? "").trim(),
              String(form.get("testArtifact") ?? "").trim(),
            ),
          );
        }}
      >
        <label>
          {device.platform === "ios"
            ? "当前候选 Runner 测试记录绝对路径（.xctestrun）"
            : "已签名主程序 HAP 绝对路径"}
          <input
            name="artifact"
            required
            disabled={view.busy}
            onChange={() => recovery.reset()}
          />
        </label>
        {device.platform === "harmony" && (
          <label>
            已签名测试 HAP 绝对路径
            <input
              name="testArtifact"
              required
              disabled={view.busy}
              onChange={() => recovery.reset()}
            />
          </label>
        )}
        {device.platform === "ios" && (
          <label>
            Apple Team ID（模拟器可留空）
            <input
              name="teamId"
              disabled={view.busy}
              onChange={() => recovery.reset()}
            />
          </label>
        )}
        <button
          disabled={
            !online ||
            view.busy ||
            !device.fenced ||
            (!device.holdId &&
              (device.platform !== "harmony" || !device.preparationId))
          }
        >
          只生成并查看恢复计划
        </button>
      </form>
      {!plan && view.error && <p role="alert">{view.error}</p>}
      {plan && (
        <>
          <RuntimeRecoveryDetails plan={plan} error={view.error} />
          <p className="muted">
            执行结果不明确时，只核对已登记阶段，不会自动重放重启命令。
          </p>
          <button
            disabled={
              !online ||
              view.busy ||
              ["completed", "cancelled"].includes(plan.status) ||
              !device.fenced ||
              (!device.holdId && plan.subject !== "preparation")
            }
            onClick={() => void perform(() => recovery.recover())}
          >
            确认执行或核对此恢复计划
          </button>
          {plan.stage === "preparing" &&
            plan.status === "needs_attention" &&
            device.preparationId && (
              <button
                disabled={!online || view.busy}
                onClick={() => void perform(() => recovery.replan())}
              >
                重新规划本次接入恢复
              </button>
            )}
          {plan.stage === "planned" && !plan.previousRounds.length && (
            <button
              disabled={!online || view.busy}
              onClick={() => void perform(() => recovery.cancelPlan())}
            >
              取消此尚未执行的恢复计划
            </button>
          )}
          <button disabled={view.busy} onClick={() => recovery.reset()}>
            暂不执行，清除此页计划
          </button>
        </>
      )}
    </div>
  );
}

export function BootRecovery({
  device,
  workspace,
  online,
  perform,
}: {
  device: Device;
  workspace: string;
  online: boolean;
  perform: Perform;
}) {
  if (
    (device.platform === "ios" || device.platform === "harmony") &&
    device.kind === "simulator"
  )
    return (
      <SimulatorRecovery
        device={device}
        workspace={workspace}
        online={online}
        perform={perform}
      />
    );
  const verified = device.capabilities["boot.identity"]?.status === "available";
  return (
    <div className="recovery-option">
      <b>2　核验重启后的设备</b>
      <p>
        先在手机上完成重启并解锁，再核对新启动世代和旧执行源的关闭证明。原未决操作不会重放。
      </p>
      {!verified ? (
        <p className="muted">
          此设备的启动身份验证能力尚未通过，当前不能使用这条恢复路径。
        </p>
      ) : (
        <form
          onSubmit={(event) => {
            event.preventDefault();
            const form = new FormData(event.currentTarget);
            const artifact = String(form.get("artifact") ?? "").trim();
            const testArtifact = String(form.get("testArtifact") ?? "").trim();
            const teamId = String(form.get("teamId") ?? "").trim();
            void perform(
              () =>
                call("input.recoverBoot", workspace, {
                  deviceId: device.deviceId,
                  ...(artifact ? { artifact } : {}),
                  ...(testArtifact ? { testArtifact } : {}),
                  ...(teamId ? { teamId } : {}),
                }),
              "恢复核验已登记，原未决结果保留。",
            );
          }}
        >
          <label>
            {device.platform === "ios"
              ? "已签名的 Runner 测试记录路径（.xctestrun）"
              : device.platform === "harmony"
                ? "已签名的主程序 HAP 路径"
                : "设备程序 APK 路径"}
            <input name="artifact" required />
          </label>
          {device.platform === "harmony" && (
            <label>
              已签名的测试 HAP 路径
              <input name="testArtifact" required />
            </label>
          )}
          {device.platform === "ios" && (
            <>
              <p className="muted">连接地址由系统开发工具核对此设备后取得。</p>
              <label>
                Apple Team ID
                <input name="teamId" />
              </label>
            </>
          )}
          <label>
            <input type="checkbox" required /> 已手动重启并解锁这台设备
          </label>
          <button disabled={!online || !device.fenced || !device.holdId}>
            核验并恢复此设备
          </button>
        </form>
      )}
    </div>
  );
}
