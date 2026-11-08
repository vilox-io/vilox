import { useEffect, useMemo, useRef, useState } from "react";
import { Modal } from "../components/ui";
import type { Device } from "../generated/protocol";
import { createDeviceRecovery, type Preparation, type RecoveryView } from "./device-recovery";

function PreparationDetails({ value }: { value: Preparation }) {
  return <>
    <p>原接入 ID：<code>{value.preparationId}</code> · {value.kind} · {value.state}</p>
    <p>设备：<code>{value.deviceId}</code> · 项目：<code>{value.workspaceId}</code></p>
    <p>保持输入隔离：{value.keepFenced ? "是" : "否"} · 记录更新：{value.updatedAt}</p>
    {value.errorCode && <p role="alert">原记录错误：{value.errorCode}</p>}
    <h4>原步骤</h4>
    {!value.steps.length && <p>原记录没有步骤。</p>}
    <ul>{value.steps.map(step => <li key={step.stepId}><code>{step.stepId}</code> · {step.kind} · <strong>{step.state}</strong>
      {step.errorCode && ` · ${step.errorCode}`}<br />资源：{step.resourceIds.join("、") || "无"}</li>)}</ul>
    <h4>已记录资源</h4>
    {!value.resources.length && <p>原记录没有已登记资源；不据此推断未知输入已经结束。</p>}
    <ul>{value.resources.map(resource => <li key={resource.resourceId}><code>{resource.resourceId}</code> · {resource.kind} · <strong>{resource.status}</strong>
      <br />归属：{resource.ownerScope} / {resource.ownerId}{resource.deviceId && ` · 设备 ${resource.deviceId}`}
      {resource.reason && <p>原因：{resource.reason}</p>}{resource.proofRef && <p>证明：<code>{resource.proofRef}</code></p>}
      {resource.metadata && <details><summary>原资源元数据</summary><pre>{JSON.stringify(resource.metadata, null, 2)}</pre></details>}
    </li>)}</ul>
    {!!value.dependencies.length && <p>原接入依赖：{value.dependencies.join("、")}。关闭流程会按原记录核对依赖资源。</p>}
  </>;
}

const explanation = {
  reconcilable: "只读回并导入原操作已存在的结果，不重放安装、启动或输入。",
  closable_before_dispatch: "关闭原执行源的派发入口，仅在原派发记录仍可证明未开始时结束该操作。",
  retirable_transaction: "只退休原记录明确归属的平台事务及其执行源；不会重跑安装，也不把未知 App 效果改写成成功。",
  unresolved: "原结果或执行源仍未确认。当前没有可执行恢复，不提供强制释放。",
  already_closed: "原操作已有闭合结论，无需再次执行恢复。",
};

export function DeviceRecovery({ workspace, device, online }: { workspace: string; device: Device; online: boolean }) {
  const context = useRef({ workspace, deviceId: device.deviceId, online });
  context.current = { workspace, deviceId: device.deviceId, online };
  const [view, setView] = useState<RecoveryView>({ ...context.current, busy: false, preparations: [], error: "" });
  const [operationId, setOperationId] = useState("");
  const [standalone, setStandalone] = useState(true);
  const [confirmed, setConfirmed] = useState(false);
  const controller = useMemo(() => createDeviceRecovery(() => context.current, setView, {
    getItem: key => localStorage.getItem(key), setItem: (key, value) => localStorage.setItem(key, value),
  }), []);
  useEffect(() => {
    controller.select(); setOperationId(""); setConfirmed(false);
    return controller.dispose;
  }, [controller, workspace, device.deviceId, online]);
  const current = view.workspace === workspace && view.deviceId === device.deviceId;
  const disabled = !current || !workspace || !online || view.busy;
  const fenced = !!view.storageError || !!view.locator && !view.locator.settled;
  const dismiss = () => { setConfirmed(false); controller.dismiss(); };
  return <section aria-label="原操作与接入记录" style={{ overflowWrap: "anywhere" }}>
    <p>当前设备：<code>{device.deviceId}</code> · 当前项目：<code>{workspace || "未选择"}</code></p>
    <p className="muted">查询原记录不会重新接入设备或重放历史操作。关闭只处理原记录可确认归属的资源，不证明未知输入已经完成。</p>
    {!online && <p role="alert">执行引擎连接尚未就绪；保留原请求，不派发恢复。</p>}
    {current && view.error && <p role="alert" className="warning-text">{view.error}</p>}
    {current && view.storageError && <p role="alert">本机定位符读取失败：{view.storageError}。没有覆盖原记录或派发恢复。</p>}
    {current && view.locator && <aside className="diagnostic">
      <h3>本机保存的原恢复请求</h3>
      <p><code>{view.locator.request.method}</code> · <code>{view.locator.request.requestId}</code></p>
      <p>原请求项目：<code>{view.locator.request.workspaceId || "独立 App 管理（无项目）"}</code></p>
      <p>{view.locator.target.kind === "preparation" ? `原接入：${view.locator.target.preparationId}` : `原操作：${view.locator.target.operationId} · 原计划：${view.locator.target.planId}`}</p>
      <p>{view.locator.settled ? "已收到原请求回执；资源是否闭合仍以原记录状态为准。" : "回执未确认。仅查询原请求状态，不再次执行。"}</p>
      {view.locator.settled && view.locator.target.kind === "preparation" && <p>原请求已结束。只有重新读取的未闭合范围发生真实变化，并再次明确确认，才会用新请求 ID 发起新的关闭动作。</p>}
      {view.locator.error && <p role="alert">{view.locator.error}</p>}
      <button type="button" disabled={disabled || !!view.storageError} onClick={() => void controller.readRequest()}>查询原恢复请求</button>
    </aside>}
    <h3>原接入记录</h3>
    <button type="button" disabled={disabled} onClick={() => void controller.readPreparations()}>读取原接入记录</button>
    {current && view.preparations.map(value => <article className="panel" key={value.preparationId}>
      <PreparationDetails value={value} />
      <button type="button" disabled={disabled || fenced || ["resources_closed", "superseded"].includes(value.state)} onClick={() => {
        setConfirmed(false); controller.review({ kind: "preparation", preparation: value });
      }}>查看关闭范围 · {value.preparationId}</button>
    </article>)}
    <h3>查询已有 App 操作</h3>
    <p className="muted">填写已有 operationId。这里不提供虚构历史，也不会创建新的 App 操作。</p>
    <label>原操作作用域<select aria-label="原操作作用域" disabled={disabled} value={standalone ? "standalone" : "workspace"} onChange={event => { setStandalone(event.target.value === "standalone"); dismiss(); }}>
      <option value="standalone">独立 App 管理（无项目）</option><option value="workspace">当前项目：{workspace}</option>
    </select></label>
    <label>已有 operationId<input aria-label="已有 operationId" value={operationId} disabled={disabled} onChange={event => { setOperationId(event.target.value); dismiss(); }} /></label>
    <button type="button" disabled={disabled || !operationId.trim()} onClick={() => void controller.readApp(operationId, standalone ? "" : workspace)}>读取原 App 操作与计划</button>
    {current && view.operation && <article className="panel">
      <h4>上次成功核对的原 App 记录</h4>
      <p>原操作：<code>{view.operation.operationId}</code> · {view.operation.action} · {view.operation.appId || "原记录未指定 App ID"}</p>
      <p>设备：<code>{view.operation.deviceId}</code> · 原项目：<code>{view.operation.workspaceId || "独立 App 管理（无项目）"}</code></p>
      <p>原状态：{view.operation.state} · 结论：{view.operation.resolution || "尚无闭合结论"}</p>
      {view.operation.sourceId && <p>原执行源：<code>{view.operation.sourceId}</code></p>}
      {view.operation.errorCode && <p role="alert">原操作错误：{view.operation.errorCode}</p>}
      {view.plan && <>
        <p>真实恢复计划：<code>{view.plan.planId}</code> · {view.plan.status} · 原记录版本 {view.plan.operationRevision}</p>
        {view.plan.reason && <p>计划原因：{view.plan.reason}</p>}
        <p>{explanation[view.plan.status]}</p>
        {["reconcilable", "closable_before_dispatch", "retirable_transaction"].includes(view.plan.status) && <button type="button" disabled={disabled || fenced} onClick={() => {
          if (view.operation && view.plan) { setConfirmed(false); controller.review({ kind: "app", operation: view.operation, plan: view.plan }); }
        }}>查看原操作恢复范围</button>}
      </>}
    </article>}
    {current && view.confirmation && <Modal title="最终确认原资源恢复" close={dismiss}>
      <p>设备：<code>{device.deviceId}</code> · 当前项目：<code>{workspace}</code></p>
      {view.confirmation.kind === "preparation" ? <><PreparationDetails value={view.confirmation.preparation} />
        {!!view.confirmation.dependencies?.length && <><h3>同时关闭的原依赖范围</h3>{view.confirmation.dependencies.map(value => <article key={value.preparationId}><PreparationDetails value={value} /></article>)}</>}
        <p>仅关闭原接入及其依赖中可确认归属的资源；正在执行的原接入会先取消并等待退出。关闭不证明未知输入已经完成；未知输入结果仍保持未知，不会重放或自动释放输入占用。</p>
      </> : <><p>原操作：<code>{view.confirmation.operation.operationId}</code></p>
        <p>原项目：<code>{view.confirmation.operation.workspaceId || "独立 App 管理（无项目）"}</code></p>
        <p>原计划：<code>{view.confirmation.plan.planId}</code> · {view.confirmation.plan.status}</p>
        <p>{explanation[view.confirmation.plan.status]}</p><p>原因：{view.confirmation.plan.reason || "原计划未提供额外原因"}</p></>}
      <p>确认后会再次核对原记录与计划。身份或状态已变化时拒绝派发；回执未知时只查询下方保存的原请求。</p>
      <label className="check-label"><input type="checkbox" checked={confirmed} onChange={event => setConfirmed(event.target.checked)} />我已核对以上原 ID、设备、项目和恢复范围</label>
      <div className="actions"><button type="button" onClick={dismiss}>取消</button>
        <button type="button" disabled={disabled || fenced || !confirmed} onClick={() => { setConfirmed(false); void controller.confirm(); }}>确认处理此原记录</button></div>
    </Modal>}
  </section>;
}
