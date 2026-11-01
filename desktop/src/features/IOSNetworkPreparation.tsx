import { useEffect, useMemo, useRef, useState } from "react";
import { call, requestReference, type StudioRequestReference } from "../bridge";
import type {
  Device,
  IOSProxyMaterials,
  IOSProxyPreparation,
  IOSProxySnapshot,
  NetworkSession,
  ProxyRoute,
} from "../generated/protocol";
import { json } from "../components/ui";

type Action = "plan" | "apply" | "verify" | "close";
type Locator = {
  scope: string;
  appId: string;
  serviceIds: string[];
  planId?: string;
  planHash?: string;
  bindingHash?: string;
  pending?: { kind: Action; request: StudioRequestReference };
};
type View = {
  preparation?: IOSProxyPreparation;
  snapshot?: IOSProxySnapshot;
  materials?: IOSProxyMaterials;
  apps: string[];
  appId: string;
  services: string[];
  deliveryUrl: string;
  approved: boolean;
  busy: boolean;
  error: string;
};
const emptyView = (): View => ({
  apps: [],
  appId: "",
  services: [],
  deliveryUrl: "",
  approved: false,
  busy: false,
  error: "",
});
const sameIds = (a: string[], b: string[]) =>
  json([...a].sort()) === json([...b].sort());
const locatorPrefix = "vilox:ios-network-preparation:";
const locatorChanged = "vilox:ios-preparation-locators";
type Identity = {
  workspace: string;
  sessionId: string;
  sessionGeneration: string;
  bindingId?: string;
  routeId: string;
  engineInstance: string;
  deviceId: string;
  platformIdentity: string;
  debugTarget?: string;
  bootIdentity?: string;
  connectionGeneration?: string;
  runtimeKind: string;
  proxyAddress: string;
  hostAddress?: string;
};
function scopeOf(bound: Identity) {
  return JSON.stringify([
    bound.workspace,
    bound.sessionId,
    bound.sessionGeneration,
    bound.bindingId,
    bound.routeId,
    bound.engineInstance,
    bound.deviceId,
    bound.platformIdentity,
    bound.debugTarget,
    bound.bootIdentity,
    bound.connectionGeneration,
    bound.runtimeKind,
    bound.proxyAddress,
  ]);
}
function originalIdentity(scope: string): Identity {
  const fields: unknown = JSON.parse(scope);
  if (
    !Array.isArray(fields) ||
    fields.length !== 13 ||
    fields.some((value) => typeof value !== "string" || !value) ||
    !["simulator", "physical"].includes(fields[11])
  )
    throw new Error("原代理计划的 scope 定位信息无效；未删除。");
  const [
    workspace,
    sessionId,
    sessionGeneration,
    bindingId,
    routeId,
    engineInstance,
    deviceId,
    platformIdentity,
    debugTarget,
    bootIdentity,
    connectionGeneration,
    runtimeKind,
    proxyAddress,
  ] = fields as string[];
  return {
    workspace,
    sessionId,
    sessionGeneration,
    bindingId,
    routeId,
    engineInstance,
    deviceId,
    platformIdentity,
    debugTarget,
    bootIdentity,
    connectionGeneration,
    runtimeKind,
    proxyAddress,
  };
}
function decodeLocator(raw: string | null, scope: string, workspace: string) {
  const value = raw ? (JSON.parse(raw) as Locator) : undefined;
  if (
    value &&
    (value.scope !== scope ||
      typeof value.appId !== "string" ||
      !Array.isArray(value.serviceIds) ||
      value.serviceIds.some((id) => typeof id !== "string") ||
      (value.planId !== undefined && typeof value.planId !== "string") ||
      (value.pending &&
        (value.pending.request.workspaceId !== workspace ||
          !value.pending.request.requestId ||
          !["plan", "apply", "verify", "close"].includes(value.pending.kind) ||
          value.pending.request.method !==
            "network.iosPreparation." + value.pending.kind)))
  )
    throw new Error("iOS 准备定位信息无效；未派发新的变更。");
  return value;
}

export function IOSNetworkPreparation({
  workspace,
  session,
  device,
  route,
  online,
}: {
  workspace: string;
  session: NetworkSession;
  device: Device;
  route: ProxyRoute;
  online: boolean;
}) {
  const bound: Identity = {
    workspace,
    sessionId: session.sessionId,
    sessionGeneration: session.generation,
    bindingId: session.bindingId,
    routeId: route.routeId,
    engineInstance: route.studioInstance,
    deviceId: device.deviceId,
    platformIdentity: device.platformIdentityRef,
    debugTarget: device.debugTarget,
    bootIdentity: device.bootIdentity,
    connectionGeneration: device.connectionGeneration,
    runtimeKind: device.kind,
    proxyAddress: route.proxyAddress,
    hostAddress: session.address,
  };
  const live =
    session.workspaceId === workspace &&
    session.state === "active" &&
    !session.borrowedBy &&
    device.platform === "ios" &&
    ["physical", "simulator"].includes(device.kind) &&
    session.deviceId === device.deviceId &&
    route.workspaceId === workspace &&
    route.sessionId === session.sessionId &&
    route.routeId === session.routeId &&
    route.deviceId === device.deviceId &&
    route.platform === "ios" &&
    route.runtimeKind === device.kind &&
    route.kind === "direct" &&
    route.state === "ready";
  return <IOSPreparationPanel bound={bound} live={live} online={online} />;
}

export function IOSPreparationHistory({
  workspace,
  online,
}: {
  workspace: string;
  online: boolean;
}) {
  type Item = { scope: string; bound: Identity; locator: Locator };
  const [listing, setListing] = useState<{
    workspace: string;
    items: Item[];
    error: string;
  }>({ workspace, items: [], error: "" });
  function refresh() {
    try {
      const items: Item[] = [],
        errors: string[] = [],
        failedScopes = new Set<string>();
      for (let index = 0; index < window.localStorage.length; index++) {
        const key = window.localStorage.key(index);
        if (!key?.startsWith(locatorPrefix)) continue;
        const scope = key.slice(locatorPrefix.length);
        try {
          const fields: unknown = JSON.parse(scope);
          if (Array.isArray(fields) && fields[0] !== workspace) continue;
          const bound = originalIdentity(scope);
          if (bound.workspace !== workspace) continue;
          const locator = decodeLocator(
            window.localStorage.getItem(key),
            scope,
            workspace,
          );
          if (locator) items.push({ scope, bound, locator });
        } catch {
          failedScopes.add(scope);
          errors.push("本机原代理计划定位信息无效或不可读取；原记录未删除。");
        }
      }
      setListing((previous) => ({
        workspace,
        items: [
          ...items,
          ...(previous.workspace === workspace
            ? previous.items.filter((item) => failedScopes.has(item.scope))
            : []),
        ],
        error: errors.join(" "),
      }));
    } catch {
      setListing((previous) => ({
        workspace,
        items: previous.workspace === workspace ? previous.items : [],
        error: "本机原代理计划列表不可读取；未隐藏或删除已有定位信息。",
      }));
    }
  }
  useEffect(() => {
    refresh();
    window.addEventListener(locatorChanged, refresh);
    window.addEventListener("storage", refresh);
    return () => {
      window.removeEventListener(locatorChanged, refresh);
      window.removeEventListener("storage", refresh);
    };
  }, [workspace]);
  const items = listing.workspace === workspace ? listing.items : [];
  return (
    <section className="details-card" aria-label="待核对的原代理计划">
      <h3>待核对的原代理计划</h3>
      <p>
        仅列本工作区本机保留的原定位符。设备、route、boot
        或会话代次已改变，也只查询和关闭原计划；不重绑或重放。
      </p>
      <button type="button" onClick={refresh}>
        刷新本机原计划定位
      </button>
      {!items.length && !listing.error && (
        <p>本工作区没有保留的原代理计划定位信息。</p>
      )}
      {listing.workspace === workspace && listing.error && (
        <p role="alert">{listing.error}</p>
      )}
      {items.map((item) => (
        <details key={item.scope}>
          <summary>
            {item.locator.planId || "原计划请求待核查"} · {item.bound.deviceId}{" "}
            · {item.locator.appId} · 原代次 {item.bound.sessionGeneration}
          </summary>
          <IOSPreparationPanel bound={item.bound} recovery online={online} />
        </details>
      ))}
    </section>
  );
}

function IOSPreparationPanel({
  bound,
  live = false,
  recovery = false,
  online,
}: {
  bound: Identity;
  live?: boolean;
  recovery?: boolean;
  online: boolean;
}) {
  const workspace = bound.workspace,
    scope = scopeOf(bound);
  const owner = useMemo(() => {
    const storageKey = locatorPrefix + scope;
    return {
      storageKey,
      raw: null as string | null,
      locator: undefined as Locator | undefined,
      busy: false,
    };
  }, [scope]);
  const [shown, setShown] = useState<{ owner: typeof owner; view: View }>({
    owner,
    view: emptyView(),
  });
  const latest = useRef({ owner, online, mounted: true, version: 0 });
  if (latest.current.owner !== owner || latest.current.online !== online)
    latest.current = {
      owner,
      online,
      mounted: true,
      version: latest.current.version + 1,
    };
  const view = shown.owner === owner ? shown.view : emptyView();
  const locator = owner.locator;
  const version = latest.current.version;
  const current = (visit = version) =>
    latest.current.mounted &&
    latest.current.owner === owner &&
    latest.current.version === visit;
  function update(patch: Partial<View>, visit = version) {
    if (current(visit))
      setShown((previous) => ({
        owner,
        view: {
          ...(previous.owner === owner ? previous.view : emptyView()),
          ...patch,
        },
      }));
  }
  function loadLocator() {
    const raw = window.localStorage.getItem(owner.storageKey);
    const value = decodeLocator(raw, scope, workspace);
    owner.raw = raw;
    owner.locator = value;
  }
  function retain(value: Locator) {
    // Another visit may already have reconciled this same request. A late
    // response cannot overwrite its newer locator, even across A→B→A.
    if (window.localStorage.getItem(owner.storageKey) !== owner.raw)
      throw new Error("原准备定位信息已由另一视图更新；请只读核查，未覆盖。");
    const raw = JSON.stringify(value);
    window.localStorage.setItem(owner.storageKey, raw);
    owner.raw = raw;
    owner.locator = value;
    window.dispatchEvent(new Event(locatorChanged));
  }
  function accept(
    value: IOSProxyPreparation,
    original: Locator,
    clearPending: boolean,
    visit = version,
  ) {
    const p = value.plan,
      b = p.binding;
    if (
      !p.id ||
      !p.hash ||
      !p.bindingHash ||
      b.workspaceId !== workspace ||
      b.sessionId !== bound.sessionId ||
      b.sessionGeneration !== bound.sessionGeneration ||
      b.networkBindingId !== bound.bindingId ||
      b.routeId !== bound.routeId ||
      b.engineInstance !== bound.engineInstance ||
      b.deviceId !== bound.deviceId ||
      b.platformIdentity !== bound.platformIdentity ||
      b.debugTarget !== bound.debugTarget ||
      b.bootIdentity !== bound.bootIdentity ||
      b.connectionGeneration !== bound.connectionGeneration ||
      b.runtimeKind !== bound.runtimeKind ||
      b.proxyAddress !== bound.proxyAddress ||
      (bound.hostAddress !== undefined &&
        b.hostAddress !== bound.hostAddress) ||
      b.appId !== original.appId ||
      p.scope !==
        (bound.runtimeKind === "simulator"
          ? "shared-mac-host"
          : "physical-manual") ||
      !sameIds(
        p.changes.map((change) => change.serviceId),
        original.serviceIds,
      ) ||
      (original.planId &&
        (p.id !== original.planId ||
          p.hash !== original.planHash ||
          p.bindingHash !== original.bindingHash))
    )
      throw new Error(
        "准备回执不属于原会话、设备、App、primary service 或计划；未确认变更。",
      );
    retain({
      ...original,
      planId: p.id,
      planHash: p.hash,
      bindingHash: p.bindingHash,
      ...(clearPending ? { pending: undefined } : {}),
    });
    update(
      {
        preparation: value,
        appId: b.appId,
        services: [...original.serviceIds],
        error: value.errorCode || "",
      },
      visit,
    );
  }
  useEffect(() => {
    latest.current.mounted = true;
    setShown({ owner, view: emptyView() });
    try {
      loadLocator();
      update({
        appId: owner.locator?.appId || "",
        services: owner.locator?.serviceIds || [],
      });
    } catch (cause) {
      update({
        busy: false,
        error: cause instanceof Error ? cause.message : "本机定位信息不可读取",
      });
    }
    if (online && !recovery) {
      void call("workspace.list", "", {})
        .then((values) => {
          const ws = values.find((value) => value.workspaceId === workspace);
          if (!ws) throw new Error("选定工作区的 App 授权不可读取");
          update({
            apps: [
              ...new Set(
                [ws.apps.ios, ...(ws.allowedApps?.ios || [])].filter(
                  (app): app is string => !!app,
                ),
              ),
            ],
          });
        })
        .catch((cause) =>
          update({
            error: cause instanceof Error ? cause.message : "App 授权读取失败",
          }),
        );
    }
    if (
      online &&
      !recovery &&
      owner.locator?.planId &&
      !owner.locator.pending &&
      !owner.busy
    )
      void read();
    return () => {
      if (latest.current.owner === owner) latest.current.mounted = false;
    };
  }, [owner, online]);
  useEffect(() => {
    function sync(event: Event) {
      if (
        owner.busy ||
        (event instanceof StorageEvent &&
          event.key !== null &&
          event.key !== owner.storageKey)
      )
        return;
      try {
        const previousRaw = owner.raw;
        loadLocator();
        if (owner.raw !== previousRaw)
          update({
            appId: owner.locator?.appId || "",
            services: owner.locator?.serviceIds || [],
            preparation: undefined,
            materials: undefined,
          });
      } catch (cause) {
        update({
          error:
            cause instanceof Error
              ? cause.message
              : "原定位信息读取失败；未删除。",
        });
      }
    }
    window.addEventListener(locatorChanged, sync);
    window.addEventListener("storage", sync);
    return () => {
      window.removeEventListener(locatorChanged, sync);
      window.removeEventListener("storage", sync);
    };
  }, [owner, online]);
  async function read() {
    if (!online || owner.busy) return;
    owner.busy = true;
    update({ busy: true, error: "" });
    try {
      loadLocator();
      const original = owner.locator;
      if (!original) return;
      let terminalError = "";
      if (original.pending) {
        const receipt = await call("request.status", workspace, {
          method: original.pending.request.method,
          requestId: original.pending.request.requestId,
        });
        if (receipt.status === "complete" && receipt.result) {
          if (receipt.result.error) {
            terminalError = receipt.result.error.code;
            if (!original.planId) {
              retain({ ...original, pending: undefined });
              update({ error: terminalError });
              return;
            }
          } else {
            accept(
              receipt.result.result as unknown as IOSProxyPreparation,
              original,
              true,
            );
          }
        } else
          update({ error: "原准备请求仍未确认；保留原定位信息，不重发变更。" });
      }
      const exact = owner.locator;
      if (exact?.planId) {
        const value = await call("network.iosPreparation.get", workspace, {
          planId: exact.planId,
        });
        accept(value, exact, !!terminalError);
        if (terminalError) update({ error: terminalError });
      }
    } catch (cause) {
      update({
        error: cause instanceof Error ? cause.message : "原准备查询失败",
      });
    } finally {
      owner.busy = false;
      update({ busy: false });
    }
  }
  async function snapshot() {
    if (
      recovery ||
      !online ||
      owner.busy ||
      bound.runtimeKind !== "simulator" ||
      owner.locator?.planId ||
      owner.locator?.pending
    )
      return;
    owner.busy = true;
    update({ busy: true, error: "" });
    try {
      const value = await call(
        "network.iosPreparation.snapshot",
        workspace,
        {},
      );
      update({ snapshot: value, services: [], approved: false });
    } catch (cause) {
      update({
        error: cause instanceof Error ? cause.message : "Mac 网络服务不可读取",
      });
    } finally {
      owner.busy = false;
      update({ busy: false });
    }
  }
  async function mutate(kind: Action) {
    if (
      !online ||
      owner.busy ||
      owner.locator?.pending ||
      (recovery ? kind !== "close" : !live)
    )
      return;
    const original = owner.locator;
    if (kind !== "plan" && !original?.planId) return;
    const request = requestReference(
      "network.iosPreparation." + kind,
      workspace,
    );
    const pending: Locator = {
      ...(original || {
        scope,
        appId: view.appId,
        serviceIds: bound.runtimeKind === "physical" ? [] : view.services,
      }),
      pending: { kind, request },
    };
    try {
      retain(pending);
    } catch (cause) {
      update({
        error:
          cause instanceof Error ? cause.message : "无法保留原请求，尚未派发",
      });
      return;
    }
    owner.busy = true;
    update({ busy: true, error: "", materials: undefined });
    try {
      let value: IOSProxyPreparation;
      if (kind === "plan")
        value = await call(
          "network.iosPreparation.plan",
          workspace,
          {
            sessionId: bound.sessionId,
            appId: pending.appId,
            serviceIds: pending.serviceIds,
            ...(view.deliveryUrl.trim()
              ? { deliveryUrl: view.deliveryUrl.trim() }
              : {}),
          },
          request.requestId,
        );
      else if (kind === "apply")
        value = await call(
          "network.iosPreparation.apply",
          workspace,
          {
            planId: original!.planId!,
            planHash: original!.planHash!,
            bindingHash: original!.bindingHash!,
            sharedHostApproved:
              bound.runtimeKind === "simulator" && view.approved,
            serviceIds: original!.serviceIds,
          },
          request.requestId,
        );
      else if (kind === "verify")
        value = await call(
          "network.iosPreparation.verify",
          workspace,
          { planId: original!.planId! },
          request.requestId,
        );
      else
        value = await call(
          "network.iosPreparation.close",
          workspace,
          { planId: original!.planId! },
          request.requestId,
        );
      accept(value, pending, true);
    } catch (cause) {
      update({
        error:
          (cause instanceof Error ? cause.message : "准备变更回执未确认") +
          "；原请求已保留，请只读核查，不会自动重发。",
      });
    } finally {
      owner.busy = false;
      update({ busy: false });
    }
  }
  async function materials() {
    if (
      !online ||
      owner.busy ||
      !owner.locator?.planId ||
      owner.locator.pending
    )
      return;
    owner.busy = true;
    update({ busy: true, error: "" });
    try {
      update({
        materials: await call("network.iosPreparation.materials", workspace, {
          planId: owner.locator.planId,
        }),
      });
    } catch (cause) {
      update({
        error: cause instanceof Error ? cause.message : "准备材料读取失败",
      });
    } finally {
      owner.busy = false;
      update({ busy: false });
    }
  }
  function forgetClosed() {
    if (
      owner.busy ||
      owner.locator?.pending ||
      view.preparation?.state !== "closed" ||
      view.preparation.plan.id !== owner.locator?.planId
    )
      return;
    try {
      if (window.localStorage.getItem(owner.storageKey) !== owner.raw)
        throw new Error("原定位信息已更新；请先只读核查，未删除。");
      window.localStorage.removeItem(owner.storageKey);
      owner.raw = null;
      owner.locator = undefined;
      update({
        preparation: undefined,
        materials: undefined,
        error: "已清除本机已关闭计划定位信息。",
      });
      window.dispatchEvent(new Event(locatorChanged));
    } catch (cause) {
      update({
        error:
          cause instanceof Error
            ? cause.message
            : "定位信息清理失败；原记录仍保留。",
      });
    }
  }
  const preparation = view.preparation,
    planned = !!locator?.planId;
  const primary = view.snapshot?.primaryServices || [];
  const primaryValid =
    primary.length > 0 &&
    primary.every((id) =>
      view.snapshot?.services.some(
        (service) => service.id === id && service.enabled,
      ),
    );
  const canPlan =
    live &&
    !planned &&
    !locator?.pending &&
    !!view.appId &&
    (bound.runtimeKind === "physical"
      ? !!view.deliveryUrl.trim()
      : primaryValid && sameIds(view.services, primary));
  const disabled = !online || view.busy || !!locator?.pending;
  return (
    <section
      className="details-card"
      aria-label={recovery ? "原 iOS 代理计划" : "iOS 网络准备"}
    >
      <h4>{recovery ? "原 iOS 代理计划" : "iOS 网络准备"}</h4>
      <p>
        固定会话 <code>{bound.sessionId}</code> · 设备{" "}
        <code>{bound.deviceId}</code> ·{" "}
        {bound.runtimeKind === "simulator"
          ? "模拟器／共享 Mac 主机"
          : "iPhone 手动设置"}{" "}
        · 代理 <code>{bound.proxyAddress}</code>
      </p>
      <p className="muted">
        离开此页保留原 plan/request
        定位信息，不自动恢复或重发未知变更。只有相同会话与设备可读回该计划。
      </p>
      {recovery && (
        <p>
          此入口只核查并关闭原 scope；不会借用当前会话、设备或 App
          创建、应用或验证新计划。原代次 {bound.sessionGeneration} · route{" "}
          <code>{bound.routeId}</code> · boot <code>{bound.bootIdentity}</code>{" "}
          · connection <code>{bound.connectionGeneration}</code>
        </p>
      )}
      {!live && !recovery && (
        <p role="alert">
          当前不是匹配的 active iOS 手工网络会话；不能派发准备变更。
        </p>
      )}
      {!recovery && (
        <label>
          授权 iOS App
          <select
            aria-label="准备目标 App"
            value={view.appId}
            disabled={disabled || planned}
            onChange={(event) => update({ appId: event.target.value })}
          >
            <option value="">明确选择 App</option>
            {view.apps.map((app) => (
              <option key={app} value={app}>
                {app}
              </option>
            ))}
            {view.appId && !view.apps.includes(view.appId) && (
              <option value={view.appId}>{view.appId}（原计划）</option>
            )}
          </select>
        </label>
      )}
      {recovery && (
        <p>
          原授权 App：<code>{locator?.appId || "待读取定位信息"}</code>
        </p>
      )}
      {!recovery && !planned && (
        <label>
          已批准的 HTTPS 材料页面（真机必填）
          <input
            aria-label="准备材料 HTTPS 地址"
            type="url"
            value={view.deliveryUrl}
            disabled={disabled}
            onChange={(event) => update({ deliveryUrl: event.target.value })}
          />
        </label>
      )}
      {!recovery && bound.runtimeKind === "simulator" && !planned && (
        <>
          <button
            type="button"
            disabled={disabled}
            onClick={() => void snapshot()}
          >
            读取 Mac primary services
          </button>
          {view.snapshot && (
            <fieldset disabled={disabled}>
              <legend>审阅当前 Mac 的全部 primary services</legend>
              <p>
                主机 {view.snapshot.hostId} · 配置集 {view.snapshot.setId}。这是
                Mac 默认路由，不是 iPhone 路由。
              </p>
              {primary.map((id) => {
                const service = view.snapshot!.services.find(
                  (item) => item.id === id,
                );
                return (
                  <label key={id} className="check-label">
                    <input
                      type="checkbox"
                      checked={view.services.includes(id)}
                      disabled={!service?.enabled}
                      onChange={(event) =>
                        update({
                          services: event.target.checked
                            ? [...view.services, id]
                            : view.services.filter((item) => item !== id),
                        })
                      }
                    />
                    {service?.name || "不可读取的 service"} ·{" "}
                    {service?.interface} · <code>{id}</code> ·{" "}
                    {view
                      .snapshot!.primaryRoutes.filter(
                        (item) => item.serviceId === id,
                      )
                      .map((item) => item.family)
                      .join(" / ")}
                  </label>
                );
              })}
              {!primaryValid && (
                <p role="alert">
                  没有完整可选的真实 primary service
                  集合；不能创建共享主机计划。
                </p>
              )}
            </fieldset>
          )}
        </>
      )}
      {!recovery && bound.runtimeKind === "physical" && (
        <p>
          真机计划不写 Mac 服务。请先记录 iPhone 原 Wi-Fi
          代理设置，再按材料手动配置代理、安装 CA
          并启用完全信任；本组件不会点击权限或证明这些操作已完成。
        </p>
      )}
      <div className="actions">
        {!recovery && (
          <button
            type="button"
            disabled={disabled || !canPlan}
            onClick={() => void mutate("plan")}
          >
            创建准备计划
          </button>
        )}
        <button
          type="button"
          disabled={!online || view.busy || (!locator && !view.error)}
          onClick={() => void read()}
        >
          只读核查原准备请求／计划
        </button>
      </div>
      {locator?.pending && (
        <p role="status">
          原 {locator.pending.kind} 请求{" "}
          <code>{locator.pending.request.requestId}</code> 未确认，不会重发。
        </p>
      )}
      {preparation && (
        <>
          <p>
            计划 <code>{preparation.plan.id}</code> · {preparation.state} ·{" "}
            {preparation.operation || "尚无变更派发"}
          </p>
          <p>
            plan hash <code>{preparation.plan.hash}</code> · binding hash{" "}
            <code>{preparation.plan.bindingHash}</code> · CA SHA-256{" "}
            <code>{preparation.plan.binding.caSha256}</code>
          </p>
          <dl>
            <dt>代理配置</dt>
            <dd>{preparation.proxyVerified ? "已读回验证" : "未证明"}</dd>
            <dt>证书信任</dt>
            <dd>{preparation.trustVerified ? "已验证" : "未证明"}</dd>
            <dt>目标 App TLS</dt>
            <dd>{preparation.appTlsVerified ? "已验证" : "未证明"}</dd>
            <dt>恢复原配置</dt>
            <dd>{preparation.restoreVerified ? "已验证" : "未证明"}</dd>
          </dl>
          <ul>
            {preparation.plan.limitations.map((item) => (
              <li key={item}>{item}</li>
            ))}
          </ul>
          {!recovery && preparation.plan.scope === "shared-mac-host" && (
            <>
              <details>
                <summary>
                  审阅冻结的主机服务变更（{preparation.plan.changes.length}）
                </summary>
                <pre>{json(preparation.plan.changes)}</pre>
              </details>
              <label className="check-label">
                <input
                  type="checkbox"
                  disabled={disabled || preparation.state !== "planned"}
                  checked={view.approved}
                  onChange={(event) =>
                    update({ approved: event.target.checked })
                  }
                />
                我授权此 plan/hash 的全部服务变更；它影响此 Mac
                的其他进程与模拟器，不是单 App 隔离。
              </label>
              <p>
                系统写入需要单独部署并授权的 writer。默认不可用时会明确返回
                IOS_MAC_PROXY_WRITER_NOT_DEPLOYED；Studio 不自动提权、sudo
                或操作系统权限。
              </p>
            </>
          )}
          <div className="actions">
            {!recovery && (
              <button
                type="button"
                disabled={
                  disabled ||
                  !live ||
                  preparation.state !== "planned" ||
                  (bound.runtimeKind === "simulator" && !view.approved)
                }
                onClick={() => void mutate("apply")}
              >
                {bound.runtimeKind === "physical"
                  ? "登记手动配置计划（不写 Mac）"
                  : "按明确授权申请应用计划"}
              </button>
            )}
            <button
              type="button"
              disabled={disabled}
              onClick={() => void materials()}
            >
              读取原计划材料
            </button>
            {!recovery && (
              <button
                type="button"
                disabled={disabled || !live}
                onClick={() => void mutate("verify")}
              >
                验证原计划读回事实
              </button>
            )}
            <button
              type="button"
              disabled={
                disabled ||
                (!recovery && !live) ||
                preparation.state === "closed"
              }
              onClick={() => void mutate("close")}
            >
              关闭／恢复原计划
            </button>
            <button
              type="button"
              disabled={disabled || preparation.state !== "closed"}
              onClick={forgetClosed}
            >
              清除已关闭计划的本机定位
            </button>
          </div>
        </>
      )}
      {view.materials && preparation && (
        <PreparationMaterials
          key={preparation.plan.id}
          value={view.materials}
        />
      )}
      {view.error && <p role="alert">{view.error}</p>}
      {!online && <p>Engine 离线；原变更定位信息仍保留，未确认系统恢复。</p>}
    </section>
  );
}

function PreparationMaterials({ value }: { value: IOSProxyMaterials }) {
  const [links, setLinks] = useState<{ name: string; url: string }[]>([]);
  useEffect(() => {
    const binary = (raw: string) =>
      Uint8Array.from(atob(raw), (char) => char.charCodeAt(0));
    const files = [
      {
        name: "ca.cer",
        blob: new Blob([binary(value.caDer)], {
          type: "application/pkix-cert",
        }),
      },
      {
        name: "capture.mobileconfig",
        blob: new Blob([binary(value.profile)], {
          type: "application/x-apple-aspen-config",
        }),
      },
      {
        name: "guide.html",
        blob: new Blob([value.guideHtml], { type: "text/html;charset=utf-8" }),
      },
    ].map((file) => ({ name: file.name, url: URL.createObjectURL(file.blob) }));
    setLinks(files);
    return () => files.forEach((file) => URL.revokeObjectURL(file.url));
  }, [value]);
  return (
    <div aria-label="原计划准备材料">
      <p>
        配置描述文件：{value.profileSigned ? "已签名" : "未签名，请审阅"} ·
        安装：{value.installed ? "已证明" : "未证明"} · 信任：
        {value.trustVerified ? "已验证" : "未证明"}。下载或二维码均不证明 App
        TLS。
      </p>
      <ul>
        {links.map((link) => (
          <li key={link.name}>
            <a href={link.url} download={link.name}>
              {link.name}
            </a>{" "}
            · SHA-256 <code>{value.sha256[link.name]}</code>
          </li>
        ))}
      </ul>
      {value.qrPng && (
        <img
          alt="原计划批准的材料页面二维码"
          width="180"
          height="180"
          src={"data:image/png;base64," + value.qrPng}
        />
      )}
      {value.qrUrl && (
        <p>
          材料页面：
          <a href={value.qrUrl} target="_blank" rel="noreferrer">
            {value.qrUrl}
          </a>
        </p>
      )}
    </div>
  );
}
