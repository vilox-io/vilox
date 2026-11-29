import { useEffect, useRef, useState } from "react";
import { call, readOriginalRequest, requestReference, requestResultUnconfirmed, StudioError, type StudioRequestReference } from "../bridge";
import { captureAuthorityMatches, captureHostRoutes, capturePreparationAvailable, capturePreparationScopes, captureReady, captureSourceTerminationSelection } from "../network-capture";
import type { CaptureAdmissionProof, CaptureSourceTerminationProof, CaptureSystemConsent, Device, HarmonyCertificateTrust, HostServiceRoute, IOSProxyPreparation, NetworkSessionCapture, NetworkCaptureAuthority, NetworkCaptureEnvironment, NetworkCaptureMaterials, NetworkCaptureScope, NetworkCaptureSourceTerminationRequest, NetworkSession } from "../generated/protocol";
import type { Perform } from "../types";
import { deviceLabel } from "../device-state";

const captureStates = {
  planned: "正在准备接入范围", authorization_required: "需要确认权限范围", preparing: "正在准备",
  ready: "接入准备已就绪", active: "正在捕获", suspended: "会话已让给运行", closing: "正在收尾与归还",
  closed: "采集已关闭", unresolved: "接入或归还尚未确认",
};
const explicitProxyCaptureStates = {
  ...captureStates,
  authorization_required: "等待批准显式代理范围", preparing: "正在核对代理路由与监听",
  ready: "显式代理范围已就绪", active: "代理接入已启用",
};
const hostRouteCaptureStates = {
  ...captureStates,
  authorization_required: "等待批准路由范围", preparing: "正在接入所选路由",
  ready: "路由捕获接入已就绪", active: "路由捕获接入已启用",
};
const permissions = { unknown: "尚未确认", required: "等待系统授权", denied: "系统授权被拒绝", granted: "已取得", revoked: "系统权限已撤销", unsupported: "当前执行器不支持" };
const strengths = { "route-only": "仅连接路由", connection: "连接级", "shared-host": "这台 Mac 的共享系统代理", device: "整台设备", targetApp: "目标 App" };
const scopes = { "explicit-proxy": "客户端显式 HTTP 代理连接", "host-route": "明确选择的设备反向路由", connection: "关联连接", device: "整台设备", apps: "明确的 App", "shared-host": "这台 Mac 的共享系统代理" };
const captureModes: Record<NetworkCaptureEnvironment["captureMode"], string> = {
  "app-vpn": "Vilox Agent VPN",
  "system-proxy": "系统 HTTP 代理",
  "transparent-proxy": "模拟器 App 透明代理",
  "host-route": "设备反向路由",
};
const operations = { attach: "接入捕获", switch: "每次尝试切换", detach: "切离捕获", restore: "归还原配置" };
const systemConsentStates: Record<CaptureSystemConsent["state"], string> = {
  not_requested: "尚未发起系统授权请求", pending: "原系统授权请求仍在处理中",
  observed: "已观察到原系统授权请求的处理结果", unknown: "原系统授权请求状态尚未确认",
};
const admissionProofs: Record<CaptureAdmissionProof["basis"], string> = {
  fenced_before_admission: "采集启动前已取消，后续授权不会启动它",
  admitted_producers_drained: "采集已停止，相关资源已关闭",
  source_terminated_and_generation_fenced: "采集源已终止，原采集已确认不会重新启动",
  ios_packet_source_retired_and_generation_fenced: "iPhone 采集已停止，原采集已确认不会重新启动；会话配置另行恢复",
};

function IOSPacketConfigurationDetails({ capture }: { capture: NetworkSessionCapture }) {
  const plan = capture.facts.iosPacketTunnelPlan;
  if (!plan) return null;
  const source = capture.facts.iosPacketTunnel;
  const restoration = capture.facts.iosPacketTunnelConfigurationRestore;
  const lease = capture.facts.iosPacketTunnelConfigurationLease ?? source?.configurationLease;
  return <section aria-label="iPhone Agent VPN">
    <h4>iPhone → Vilox Agent → 这台电脑</h4>
    <p>由 Agent 建立加密隧道，无需填写电脑地址，也不修改 Wi-Fi 代理。此连接会包含其他 App 的流量，无法按 App 进程归属。</p>
    <dl className="capture-facts">
      <div><dt>手机 VPN</dt><dd>{restoration?.configurationRestored ? restoration.systemVPNStatus : source?.systemVPNStatus ?? "尚未读取系统状态"}</dd></div>
      <div><dt>数据传输</dt><dd>{source?.carrierState === "closed" ? "隧道已关闭" : source?.carrierState === "authenticated" ? "电脑身份已核对" : "等待实际连接"}</dd></div>
      <div><dt>会话配置</dt><dd>{lease?.state === "retained-inactive" ? "VPN 已停止，配置保留供本会话后续用例使用" : lease?.state === "restored" ? "会话原配置已恢复" : "结束会话时恢复原配置"}</dd></div>
    </dl>
    <p>同一批准范围内，各用例使用独立采集并正常收尾；更换电脑身份、设备源或路由策略需要重新确认。</p>
    <details><summary>检查连接范围、电脑身份、DNS 与恢复计划</summary>
      <pre>{JSON.stringify({ planHash: capture.facts.iosPacketTunnelPlanHash, plan }, null, 2)}</pre>
    </details>
  </section>;
}

function HostProxyConfigurationDetails({ configuration }: { configuration: IOSProxyPreparation }) {
  const plan = configuration.plan;
  return <section aria-label="Mac 共享系统代理配置">
    <h4>Mac 共享 HTTP(S) 代理 · {configuration.state}</h4>
    <p>影响所选 Mac 网络连接上的系统代理客户端及模拟器，不是单 App 或单模拟器隔离。仅用于手工抓包与 Mock，Run 不会借用此范围。</p>
    <p>原 HTTP/HTTPS 上游在 Engine 出站中保留；SOCKS、PAC 和绕过规则保持原值。活动自动代理或无法等价保留的上游会在系统写入前拒绝。</p>
    <p>Mac 必须已经信任此确切 CA。Vilox 不在此授权中安装证书；模拟器信任和目标 App 接受 HTTPS 仍需单独核对。</p>
    <p>本次配置 SHA-256：<code>{plan.hash}</code></p>
    <details><summary>检查完整原配置、修改与恢复范围</summary>
      <pre>{JSON.stringify({ original: plan.original, changes: plan.changes, limitations: plan.limitations }, null, 2)}</pre>
    </details>
    {!!configuration.readback?.hostId && <details><summary>系统配置实际读回</summary><pre>{JSON.stringify(configuration.readback, null, 2)}</pre></details>}
    {configuration.errorCode && <p role="alert">{configuration.errorCode}</p>}
  </section>;
}

function SourceTerminationDetails({ proof }: { proof: CaptureSourceTerminationProof }) {
  return <details><summary>采集源退出确认详情</summary><dl>
    <dt>源终止请求 ID</dt><dd><code>{proof.requestId}</code></dd>
    <dt>原设备准备 ID</dt><dd><code>{proof.preparationId}</code></dd>
    <dt>原连接代次</dt><dd><code>{proof.connectionGeneration}</code></dd>
    <dt>采集源资源 ID</dt><dd><code>{proof.sourceResourceId}</code></dd>
    <dt>接入封锁 SHA-256</dt><dd><code>{proof.fenceSha256}</code></dd>
    <dt>接入封锁证据</dt><dd><code>{proof.fenceProofRef}</code></dd>
    <dt>源退出证据</dt><dd><code>{proof.terminationProofRef}</code></dd>
    <dt>平台状态证据</dt><dd><code>{proof.platformStateProofRef}</code></dd>
  </dl><p>此确认保留原停止操作和系统授权的历史结果，不把未知结果改写为成功或取消。</p></details>;
}

export function NetworkCaptureStatus({ session, device }: { session: NetworkSession; device?: Device }) {
  const capture = session.capture;
  const explicitProxy = capture?.scope.requested.kind === "explicit-proxy";
  const hostRouteCapture = capture?.scope.requested.kind === "host-route";
  const hostRouteDefinition = hostRouteCapture && capture?.scope.authority.kind === "definition";
  const retirementRefs = hostRouteCapture && capture?.facts.hostRouteAttachmentId
    ? capture.facts.evidenceRefs.filter(ref => ref.startsWith("host-route-capture-retired:" + capture.facts.hostRouteAttachmentId + ":")) : [];
  const routeCaptureClosed = hostRouteCapture && capture?.state === "closed" && retirementRefs.length > 0;
  const scopeApproved = !!capture?.scopeHash && capture.grant?.scopeHash === capture.scopeHash;
  const unsupportedSimulatorVpn = !hostRouteCapture && device?.platform === "harmony" && device.kind === "simulator" && !!capture?.facts.nativeCaptureId;
  const systemConsent = capture?.facts.systemConsent;
  const admissionProof = capture?.facts.admissionProof;
  const sourceTermination = capture?.facts.sourceTermination;
  return <div className="capture-status" aria-label="网络会话接入与归还状态">
    <p><strong>{session.owner.kind === "run" ? "运行持有网络会话" : "手工持有网络会话"}</strong>{!capture && " · 尚未准备设备流量接入"}</p>
    {session.owner.kind === "run" ? <>
      <p>运行 ID：<code>{session.owner.runId}</code> · 冻结目标：<code>{session.owner.definitionHash}</code></p>
      <p>{hostRouteCapture ? "运行正在借用所选反向路由；各次尝试独立接入，收尾后归还原手工会话。原手工范围仅在原批准仍有效时恢复。" : "运行正在使用此会话；收尾完成后由引擎归还原有会话及配置。"}</p>
    </> : <p>会话持有人：<code>{session.owner.principalId}</code></p>}
    {capture && <>
      <p>{capture.scope.authority.kind === "definition" ? <>已准备的权限绑定冻结目标：<code>{capture.scope.authority.definitionHash}</code></>
        : <>已准备的手工权限主体：<code>{capture.scope.authority.principalId}</code></>}</p>
      <dl className="capture-facts">
        <div><dt>{hostRouteCapture ? "路由接入状态" : explicitProxy ? "代理接入状态" : "采集状态"}</dt><dd>{unsupportedSimulatorVpn && capture.state !== "closed" ? "此 VPN 采集记录不受模拟器支持" : hostRouteDefinition && capture.state === "ready" ? session.owner.kind === "run" ? "本次尝试正在接入所选路由" : "冻结目标范围已就绪，等待 Run 借用" : (explicitProxy ? explicitProxyCaptureStates : hostRouteCapture ? hostRouteCaptureStates : captureStates)[capture.state]}</dd></div>
        {!explicitProxy && !hostRouteCapture && <div><dt>原系统授权请求</dt><dd>{systemConsent ? unsupportedSimulatorVpn && systemConsent.state === "pending" ? "原 VPN 系统授权结果尚未确认" : systemConsentStates[systemConsent.state] : "未提供原系统授权请求事实"}</dd></div>}
        <div><dt>{hostRouteCapture ? "路由捕获资源关闭" : "资源关闭确认"}</dt><dd>{explicitProxy ? capture.state === "closed" && capture.facts.evidenceRefs.some(ref => ref.startsWith("explicit-proxy-route-retired:")) ? "代理监听与路由已关闭，退休引用已读回" : "监听、尝试与路由按各自资源状态收尾" : hostRouteCapture ? routeCaptureClosed ? "本次采集接入已关闭，退休引用已读回" : capture.state === "closed" ? "本次采集已标记关闭，退休引用尚未提供" : "本次路由采集接入尚未关闭" : admissionProof ? admissionProofs[admissionProof.basis] : "尚无关闭确认"}</dd></div>
        {!explicitProxy && !hostRouteCapture && <div><dt>采集源退出</dt><dd>{sourceTermination ? "采集源已确认终止" : "尚无采集源退出确认"}</dd></div>}
        <div><dt>{hostRouteCapture || explicitProxy ? "范围批准" : unsupportedSimulatorVpn ? "原 VPN 系统权限记录" : "系统权限"}</dt><dd>{hostRouteCapture || explicitProxy ? scopeApproved ? "已批准" : "尚未批准" : unsupportedSimulatorVpn && capture.facts.permission === "required" ? "原 VPN 采集未取得授权" : permissions[capture.facts.permission]}</dd></div>
        <div><dt>实际归属强度</dt><dd>{strengths[capture.facts.sourceStrength]}</dd></div>
        <div><dt>{hostRouteCapture ? "此路由的新连接流量" : explicitProxy ? "真实请求捕获" : "代理配置"}</dt><dd>{hostRouteCapture ? capture.facts.trafficVerified ? "已读回此路由的流量证据" : "尚无此路由的流量证明" : explicitProxy ? capture.facts.proxyVerified ? "已捕获此连接的真实请求" : "尚无真实请求证明" : capture.facts.proxyVerified ? "已核对" : "未证明"}</dd></div>
        <div><dt>{explicitProxy ? "HTTPS 证书信任" : "证书信任"}</dt><dd>{capture.facts.trustVerified ? "已证明" : "未证明"}</dd></div>
        <div><dt>{explicitProxy ? "App HTTPS 接受情况" : "App TLS"}</dt><dd>{capture.facts.appTlsVerified ? "已证明" : "未证明"}</dd></div>
        {!explicitProxy && !hostRouteCapture && <div><dt>原配置归还</dt><dd>{capture.facts.restoreVerified ? "已核对" : "尚未证明"}</dd></div>}
      </dl>
      {capture.facts.iosPacketTunnelPlan && <IOSPacketConfigurationDetails capture={capture} />}
      {capture.facts.hostProxyConfiguration && <HostProxyConfigurationDetails configuration={capture.facts.hostProxyConfiguration} />}
      {explicitProxy && <p>仅接收已批准 HTTP 代理端点上的真实连接。客户端自行使用显式代理；不启动 VPN 或系统扩展，不修改系统代理，不证明 App 进程或 UID 归属。流量、HTTPS 信任和资源关闭分别核验。</p>}
      {hostRouteCapture && <>
        <p>所选路由：<code>{capture.scope.requested.hostRouteId}</code> · 接入记录：{capture.facts.hostRouteAttachmentId ? <code>{capture.facts.hostRouteAttachmentId}</code> : "尚未提供"}</p>
        {capture.facts.hostRouteId && <p>实际路由：<code>{capture.facts.hostRouteId}</code></p>}
        {!!retirementRefs.length && <details><summary>本次采集接入退休引用</summary>{retirementRefs.map(ref => <p key={ref}><code>{ref}</code></p>)}</details>}
        <p className="muted">关闭确认仅针对本次采集接入；反向路由本身的状态与移除由设备路由管理独立核对。此接入不接管系统网络配置。</p>
        <p className="muted">仅捕获本次采集接入启用后经此路由建立的新连接，旧连接不会自动纳入。路由连接不证明 App UID 归属；不会改写 App 请求或修改这台 Mac 的网络配置。</p>
        <p className="muted">路由接入、实际流量、HTTPS 证书信任、App 接受 TLS 和本次采集接入关闭分别核对。接入记录存在不证明已经捕获流量或取得 TLS 信任；此范围无需 VPN 系统授权。</p>
        <p className="muted">可按需读取本会话的 CA 与接入说明；读取或下载不会安装或信任证书。HTTP 无需证书材料，HTTPS 信任与目标 App 接受情况仍需独立证据。</p>
      </>}
      {hostRouteDefinition && <p className="muted">准备阶段仅表示冻结目标范围已就绪，尚未启用捕获。实际 Run 借用原路由，每次尝试核验真实 App 生命周期并建立独立采集接入；结束后归还原手工会话，原手工范围仅在原批准仍有效时恢复。</p>}
      {!hostRouteCapture && systemConsent?.requestId && <p>原系统授权请求 ID：<code>{systemConsent.requestId}</code></p>}
      {!hostRouteCapture && systemConsent?.state === "pending" && <p role="status" className="warning-text">
        {unsupportedSimulatorVpn ? (capture.state === "closed" ? "原 VPN 采集已关闭；保留原系统授权记录，无需等待或再次批准 VPN。" : "此 VPN 采集记录不受模拟器支持，保留原结果并收尾；无需等待或再次批准 VPN。") : capture.state === "closed" ? "采集已关闭；此前发起的系统授权仍待处理，后续授权不会重新启动这次采集" : "原系统授权请求仍在处理中，尚不能据此认定已取得系统权限或正在捕获。"}
      </p>}
      {!hostRouteCapture && systemConsent?.state === "unknown" && <p className="muted">尚未确认原系统授权请求的处理结果，不能据此认定已授权或已取消。</p>}
      {!hostRouteCapture && admissionProof && <details><summary>资源关闭确认详情</summary>
        <dl>
          <dt>采集代次</dt><dd><code>{admissionProof.generation}</code></dd>
          <dt>采集计划 SHA-256</dt><dd><code>{admissionProof.planHash}</code></dd>
          <dt>原停止请求 ID</dt><dd>{admissionProof.stopRequestId ? <code>{admissionProof.stopRequestId}</code> : "尚未提供原停止请求 ID"}</dd>
          <dt>关闭依据</dt><dd>{admissionProofs[admissionProof.basis]}</dd>
        </dl>
        <p>此关闭确认只针对所示采集代次，不证明系统已取消授权请求，也不授权后续采集。</p>
        {admissionProof.sourceTermination && <SourceTerminationDetails proof={admissionProof.sourceTermination} />}
      </details>}
      {sourceTermination && <>
        {capture.state !== "closed" && <p role="status">采集源已终止，会话尚未完成收尾。请先在“设备与 App”重新准备此设备，再回来完成会话收尾；这不会再次终止新的设备连接。</p>}
        <SourceTerminationDetails proof={sourceTermination} />
      </>}
      {!hostRouteCapture && !unsupportedSimulatorVpn && capture.facts.platform === "harmony" && capture.facts.nativeCaptureId && capture.facts.permission === "unknown" && <p className="muted">系统接口无法查询留存的 VPN 授权；当前尚未证明系统权限或实际 VPN 接入。</p>}
      {capture.facts.configuredScope && <p className="muted">实际配置范围：{scopes[capture.facts.configuredScope.kind]}{capture.facts.configuredScope.appIds?.length ? ` · ${capture.facts.configuredScope.appIds.join("、")}` : ""}{capture.facts.configuredScope.hostRouteId ? ` · ${capture.facts.configuredScope.hostRouteId}` : ""}。</p>}
      {capture.facts.errorCode && <p role="alert">{capture.facts.errorCode}</p>}
    </>}
    {session.handover && <p className="muted">原手工会话记录已保留，归还由引擎在关键资源关闭后完成。无需逐用例手动恢复。</p>}
  </div>;
}

function HostRouteServerTrust({ route }: { route: HostServiceRoute }) {
  // Upstream trust is decided by the Engine from the certificate chain (system
  // roots or the single Vilox CA; hostname and chain always verified). Only the
  // outcome is shown, never a trust choice.
  const state = !route.hostOrigin.startsWith("https://") ? "HTTP 服务，无需证书校验"
    : route.errorCode ? route.errorCode : route.state === "ready" ? "证书校验正常" : "尚未完成证书校验";
  return <section aria-label="服务器证书校验">
    <p><strong>服务器证书校验</strong> · <code>{route.hostOrigin}</code>：{state}</p>
  </section>;
}

const harmonyCertificateStates: Record<HarmonyCertificateTrust["state"], string> = {
  enabled: "已找到并启用本次 CA，无需重复安装",
  disabled: "已找到本次 CA，但尚未启用",
  absent: "未找到本次 CA，请从 Vilox Agent 安装",
  not_queried: "尚未查询",
  unsupported: "当前系统不支持查询",
  permission_denied: "系统未允许查询",
  unknown: "本次查询未能确认",
};

function CaptureMaterials({ value, hostRoute }: { value: NetworkCaptureMaterials; hostRoute: boolean }) {
  const [links, setLinks] = useState<{ name: string; url: string }[]>([]);
  const harmonyTrust = value.caMaterial?.record.trust;
  useEffect(() => {
    const binary = (raw: string) => Uint8Array.from(atob(raw), char => char.charCodeAt(0));
    const files = [
      ...(value.caDer ? [{ name: "ca.cer", blob: new Blob([binary(value.caDer)], { type: "application/pkix-cert" }) }] : []),
      ...(value.profile ? [{ name: "capture.mobileconfig", blob: new Blob([binary(value.profile)], { type: "application/x-apple-aspen-config" }) }] : []),
      ...(value.guideHtml ? [{ name: "guide.html", blob: new Blob([value.guideHtml], { type: "text/html;charset=utf-8" }) }] : []),
    ].map(file => ({ name: file.name, url: URL.createObjectURL(file.blob) }));
    setLinks(files);
    return () => files.forEach(file => URL.revokeObjectURL(file.url));
  }, [value]);
  return <section aria-label="网络会话准备材料">
    {hostRoute && <p>设备 HTTPS 接入材料：此处 CA 供设备接入使用，与服务器证书验证相互独立。可下载材料不代表设备已信任或目标 App 已接受 HTTPS。</p>}
    {harmonyTrust ? <p>鸿蒙当前用户证书库：{harmonyCertificateStates[harmonyTrust.state]}。目标 App 是否接受此证书，仍以实际 HTTPS 握手为准。</p>
      : <p>安装：{value.installed ? "已证明" : "未证明"} · 信任：{value.trustVerified ? "已证明" : "未证明"}{value.profile ? ` · 描述文件${value.profileSigned ? "已签名" : "未签名，请审阅"}` : ""}。材料、二维码和下载都不证明 App TLS。</p>}
    {links.map(link => <p key={link.name}><a href={link.url} download={link.name}>{link.name}</a>{link.name === "guide.html" && <> · <a href={link.url} target="_blank" rel="noreferrer">查看配置说明与二维码能力</a></>} · SHA-256 <code>{value.sha256[link.name]}</code></p>)}
    {value.qrPng && <img alt="此网络会话的接入材料二维码" width="180" height="180" src={"data:image/png;base64," + value.qrPng} />}
    {value.qrUrl && <p><a href={value.qrUrl} target="_blank" rel="noreferrer">打开 Engine 发布的设备接入材料</a>。二维码复用本次设备路由；无需保持 Studio 打开，关闭网络会话后失效。首次公共 CA 下载使用 HTTP，请对照此处指纹；下载不等于安装或信任。</p>}
  </section>;
}

// Only the original transport locator is retained here. Capture state and
// restoration decisions always come from the Session owned by Engine.
function readLocator(key: string, workspace: string) {
  const raw = localStorage.getItem(key);
  if (!raw) return null;
  const value = JSON.parse(raw) as StudioRequestReference;
  if (!value || !["network.prepare", "network.authorize", "network.verify", "network.close"].includes(value.method) || value.workspaceId !== workspace || (typeof value.requestId !== "string" || !value.requestId))
    throw new Error("原网络请求定位符无效，请保留本机记录并核查原请求。");
  return value;
}

export function NetworkCaptureControls({ workspace, session, devices, online, perform, authority, manualPrincipalId, appIds = [], automatic = false, closable = false, onBlocked, onAvailability, onChange }: {
  workspace: string; session: NetworkSession; devices: Device[]; online: boolean; perform: Perform;
  authority: NetworkCaptureAuthority; manualPrincipalId?: string; appIds?: string[]; automatic?: boolean; closable?: boolean; onBlocked?: (blocked: boolean) => void; onAvailability?: (available: boolean) => void; onChange: (session: NetworkSession) => void;
}) {
  const storageKey = "vilox:network-capture-request:" + JSON.stringify([workspace, session.sessionId]);
  const [pending, setPending] = useState<StudioRequestReference | null>(null);
  const [locatorError, setLocatorError] = useState("");
  const [locatorLoaded, setLocatorLoaded] = useState(false);
  const [environment, setEnvironment] = useState<NetworkCaptureEnvironment | null>(null);
  const [materials, setMaterials] = useState<{ scope: string; value: NetworkCaptureMaterials } | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [revision, setRevision] = useState(0);
  const [routeInventory, setRouteInventory] = useState<{ key: string; routes: HostServiceRoute[]; loading: boolean; error: string } | null>(null);
  const [sourceReadback, setSourceReadback] = useState<{ key: string; selection?: NetworkCaptureSourceTerminationRequest; loading: boolean; error: string } | null>(null);
  const [requestedHostRouteId, setRequestedHostRouteId] = useState("");
  const [requestedKind, setRequestedKind] = useState<NetworkCaptureScope["kind"] | "">("");
  const [edited, setEdited] = useState(false);
  const [manualPreparation, setManualPreparation] = useState(false);
  const [requestedApps, setRequestedApps] = useState(appIds.join("\n"));
  const key = JSON.stringify([workspace, session.sessionId]);
  const scopeKey = JSON.stringify([key, authority, manualPrincipalId, session.capture?.scopeHash]);
  const displayedScope = useRef(scopeKey);
  displayedScope.current = scopeKey;
  const preparationAuthority: NetworkCaptureAuthority = manualPreparation && manualPrincipalId
    ? { kind: "manual", principalId: manualPrincipalId } : authority;
  // Authority can change as this Session's request succeeds. That change resets
  // scope editing, but the same request owner must still settle busy and pending.
  const owner = useRef({ key, revision: 0, mounted: true });
  if (owner.current.key !== key) owner.current = { key, revision: owner.current.revision + 1, mounted: true };
  const prepared = useRef(new Set<string>());
  const inFlight = useRef(false);
  const device = devices.find(item => item.deviceId === session.deviceId);
  const capture = session.capture;
  const explicitProxy = capture?.scope.requested.kind === "explicit-proxy";
  const hostRouteCapture = capture?.scope.requested.kind === "host-route";
  const hostRouteDefinition = hostRouteCapture && capture?.scope.authority.kind === "definition";
  const authorityMatches = captureAuthorityMatches(session, authority);
  const matching = authorityMatches && (!device || !!capture &&
    capture.scope.deviceIdentity === device.platformIdentityRef && capture.scope.bootIdentity === device.bootIdentity && capture.scope.connectionGeneration === device.connectionGeneration);
  const ready = (hostRouteCapture ? !!environment?.hostRouteAvailable : capturePreparationAvailable(environment) && !environment?.captureErrorCode) && captureReady(session, authority, device);
  const granted = !!capture?.scopeHash && capture.grant?.scopeHash === capture.scopeHash;
  const approvedPreparationPending = granted && capture?.state === "preparing";
  const awaitingHarmonyConsentUI = approvedPreparationPending && device?.platform === "harmony" && device.kind === "physical" &&
    capture?.facts.systemConsent?.state === "not_requested";
  const systemConsentPending = !hostRouteCapture && capture?.facts.systemConsent?.state === "pending";
  const sourceTermination = capture?.facts.sourceTermination;
  const sourceControls = closable && !hostRouteCapture && !explicitProxy && session.owner.kind === "manual" && capture?.facts.platform === "harmony" &&
    !!capture.facts.nativeCaptureId && (capture.state !== "closed" || !!sourceTermination) && session.state !== "ended";
  const sourceKey = JSON.stringify([key, owner.current.revision, revision, online, sourceControls, session.generation, session.state,
    capture?.scopeHash, capture?.updatedAt, capture?.scope.workspaceId, capture?.scope.sessionId, capture?.scope.deviceId,
    capture?.scope.deviceIdentity, capture?.scope.bootIdentity, sourceTermination?.preparationId, sourceTermination?.connectionGeneration,
    device?.deviceId, device?.platform, device?.kind, device?.platformIdentityRef, device?.bootIdentity, device?.preparationId,
    device?.connectionGeneration, device?.sessionId, device?.debugTarget, device?.epoch]);
  const sourceOwner = useRef(sourceKey);
  sourceOwner.current = sourceKey;
  const sourceSelection = sourceTermination ? captureSourceTerminationSelection(session, device)
    : sourceReadback?.key === sourceKey ? sourceReadback.selection : undefined;
  const sourceReadError = sourceReadback?.key === sourceKey ? sourceReadback.error : "";
  const sourceReading = sourceReadback?.key === sourceKey && sourceReadback.loading;
  const sourceContinuationReady = !!sourceTermination && !!device && !!device.preparationId && device.preparationId !== sourceTermination.preparationId &&
    !!device.connectionGeneration && !device.fenced && device.control?.status === "connected" && device.readiness.program?.status === "ready" &&
    device.platformIdentityRef === capture?.scope.deviceIdentity && device.bootIdentity === capture.scope.bootIdentity;
  const needsSystemAuthorization = !hostRouteCapture && !!capture && ["required", "denied", "revoked"].includes(capture.facts.permission);
  useEffect(() => {
    owner.current.mounted = true;
    try { setPending(readLocator(storageKey, workspace)); setLocatorError(""); }
    catch (cause) { setLocatorError(cause instanceof Error ? cause.message : "原网络请求定位符无法读取。"); }
    setLocatorLoaded(true);
    return () => { owner.current.mounted = false; owner.current.revision++; };
  }, [storageKey]);
  useEffect(() => { setMaterials(null); setError(""); setRequestedKind(""); setRequestedHostRouteId(""); setRequestedApps(appIds.join("\n")); setEdited(false); setManualPreparation(false); }, [scopeKey]);
  useEffect(() => {
    let active = true;
    setSourceReadback(null);
    if (!sourceControls || sourceTermination) return;
    if (!online || !device?.preparationId) {
      setSourceReadback({ key: sourceKey, loading: false, error: "当前设备离线或尚无当前接入记录，不能确定原采集源。" });
      return;
    }
    setSourceReadback({ key: sourceKey, loading: true, error: "" });
    void call("device.preparations", workspace, { deviceId: device.deviceId }).then(records => {
      if (!active || sourceOwner.current !== sourceKey) return;
      if (session.workspaceId !== workspace) throw new Error("当前网络会话不属于所选项目，未派发采集源终止。");
      const matches = records.filter(record => record.preparationId === device.preparationId);
      if (matches.length !== 1) throw new Error("未读到唯一的当前接入记录，不能推断原采集源。");
      const selection = captureSourceTerminationSelection(session, device, matches[0]);
      setSourceReadback({ key: sourceKey, selection, loading: false, error: "" });
    }).catch(cause => {
      if (active && sourceOwner.current === sourceKey)
        setSourceReadback({ key: sourceKey, loading: false, error: cause instanceof Error ? cause.message : "当前接入的配置来源无法读取。" });
    });
    return () => { active = false; };
  }, [sourceKey]);
  useEffect(() => {
    let active = true;
    setEnvironment(null);
    if (!online || session.owner.kind !== "manual" || !session.deviceId || session.state !== "active") return;
    void call("network.environment", workspace, { sessionId: session.sessionId }).then(value => {
      if (active) { setEnvironment(value); setError(""); }
    }).catch(cause => { if (active) setError(cause instanceof Error ? cause.message : "当前接入环境无法读取。"); });
    return () => { active = false; };
  }, [workspace, session.sessionId, session.owner.kind, session.state, online, revision]);
  const routeKey = JSON.stringify([key, session.deviceId, device?.platformIdentityRef, device?.platform, device?.bootIdentity, device?.connectionGeneration, session.owner.kind, session.state, online, revision]);
  const routeOwner = useRef(routeKey);
  routeOwner.current = routeKey;
  useEffect(() => {
    let active = true;
    setRouteInventory(null);
    if (!online || !environment?.hostRouteAvailable || session.owner.kind !== "manual" || session.state !== "active" || !device) return;
    setRouteInventory({ key: routeKey, routes: [], loading: true, error: "" });
    void call("device.route.list", workspace, {}).then(routes => {
      if (active && routeOwner.current === routeKey) setRouteInventory({ key: routeKey, routes, loading: false, error: "" });
    }).catch(cause => {
      if (active && routeOwner.current === routeKey) setRouteInventory({ key: routeKey, routes: [], loading: false, error: cause instanceof Error ? cause.message : String(cause) });
    });
    return () => { active = false; };
  }, [routeKey, environment?.hostRouteAvailable]);
  const routes = captureHostRoutes(routeInventory?.key === routeKey ? routeInventory.routes : [], workspace, session, device);
  const selectedRoute = routes.find(route => route.routeId === requestedHostRouteId);
  const preparedRoute = matching && hostRouteCapture && capture?.scope.workspaceId === workspace &&
    capture.scope.sessionId === session.sessionId && capture.scope.deviceId === session.deviceId
    ? routes.find(route => route.routeId === capture.scope.requested.hostRouteId && route.routeId === capture.facts.hostRouteId) : undefined;
  const available = capturePreparationScopes(environment);
  const defaultScopes = available.filter(value => value !== "host-route" && value !== "explicit-proxy");
  const iosSimulator = device?.platform === "ios" && device.kind === "simulator";
  const existingKind = capture?.scope.requested.kind;
  const kind = requestedKind || (existingKind && available.includes(existingKind) ? existingKind : iosSimulator ? "" : defaultScopes.includes("apps") && requestedApps.trim() ? "apps" : defaultScopes.includes("connection") ? "connection" : defaultScopes.length === 1 ? defaultScopes[0] : "");
  const apps = requestedApps.split(/\r?\n/).map(value => value.trim()).filter(Boolean);
  const serviceIds = kind === "shared-host" ? environment?.hostProxy?.primaryServices ?? [] : [];
  const preparationAvailable = capturePreparationAvailable(environment);
  const currentCaptureAvailable = kind === "host-route" ? !!environment?.hostRouteAvailable : kind === "explicit-proxy" ? !!environment?.explicitProxyAvailable : !!environment?.captureAvailable && environment.requestedScopes.some(scope => scope === kind);
  const canPrepare = preparationAvailable && !!environment && !!kind && available.includes(kind) &&
    (kind !== "shared-host" || preparationAuthority.kind === "manual") &&
    (kind === "host-route" ? !!selectedRoute : (kind !== "apps" || apps.length > 0) && (kind !== "shared-host" || serviceIds.length > 0));
  const preparationKey = JSON.stringify([key, preparationAuthority, kind, apps, serviceIds, requestedHostRouteId, device?.platformIdentityRef, device?.bootIdentity, device?.connectionGeneration]);
  const blocked = !locatorLoaded || busy || !!pending || !!locatorError;
  useEffect(() => { onBlocked?.(blocked || edited || !!environment?.captureErrorCode && kind !== "host-route" && kind !== "explicit-proxy"); }, [blocked, edited, environment?.captureErrorCode, kind, onBlocked]);
  useEffect(() => { onAvailability?.(currentCaptureAvailable); }, [currentCaptureAvailable, onAvailability]);
  const unavailable = !online || blocked || session.owner.kind !== "manual";
  const disabled = unavailable || session.state !== "active";

  function adopt(value: NetworkSession) {
    if (!value || value.workspaceId !== workspace || value.sessionId !== session.sessionId || !value.owner || !value.generation)
      throw new Error("网络会话读回身份不一致，未确认操作结果。");
    onChange(value);
  }
  async function readCurrentSession() {
    const sessions = await call("network.status", workspace, {});
    const current = sessions.find(item => item.sessionId === session.sessionId && item.workspaceId === workspace);
    if (!current) throw new Error("当前清单未包含原网络会话；保留原请求定位符，归还状态未确认。");
    return current;
  }
  async function mutate(request: StudioRequestReference, invoke: () => Promise<NetworkSession>) {
    if (unavailable || inFlight.current || request.method !== "network.close" && session.state !== "active") return;
    inFlight.current = true;
    const visit = owner.current.revision;
    const current = () => owner.current.mounted && owner.current.revision === visit;
    setBusy(true); setError("");
    const value = await perform(async () => {
      // Save before dispatch so a lost response can only be read by original ID.
      localStorage.setItem(storageKey, JSON.stringify(request));
      try {
        const value = await invoke();
        if (current()) adopt(value);
        localStorage.removeItem(storageKey);
        if (current()) setPending(null);
        return value;
      } catch (cause) {
        const uncertain = requestResultUnconfirmed(cause);
        if (!uncertain) localStorage.removeItem(storageKey);
        if (current()) {
          setPending(uncertain ? request : null);
          setError(cause instanceof Error ? cause.message : "网络操作结果未确认。");
        }
        throw cause;
      }
    });
    inFlight.current = false;
    if (current()) setBusy(false);
    return value;
  }
  async function closeSession(sourceTermination?: NetworkCaptureSourceTerminationRequest, selectedSourceKey?: string) {
    if (sourceTermination && (!owner.current.mounted || sourceOwner.current !== selectedSourceKey)) {
      setError("当前设备连接或采集来源已变化，请重新核对；未派发采集源终止。");
      return;
    }
    const request = requestReference("network.close", workspace);
    const visit = owner.current.revision;
    await mutate(request, async () => {
      if (sourceTermination && (!owner.current.mounted || owner.current.revision !== visit || sourceOwner.current !== selectedSourceKey))
        throw new StudioError("NETWORK_CAPTURE_SOURCE_SELECTION_CHANGED", "当前设备连接或采集来源已变化；未派发采集源终止。");
      try {
        await call("network.close", workspace, { sessionId: session.sessionId, ...(sourceTermination ? { sourceTermination } : {}) }, request.requestId);
      } catch (cause) {
        // A settled close error may still have durably terminated its source.
        // Read those facts without replaying an uncertain original request.
        if (!requestResultUnconfirmed(cause)) {
          const current = await readCurrentSession();
          if (owner.current.mounted && owner.current.revision === visit) adopt(current);
        }
        throw cause;
      }
      return readCurrentSession();
    });
  }
  async function prepare() {
    if (!canPrepare || !kind) return;
    const visit = owner.current.revision;
    prepared.current.add(preparationKey);
    const request = requestReference("network.prepare", workspace);
    const value = await mutate(request, () => call("network.prepare", workspace, {
      sessionId: session.sessionId, expectedGeneration: session.generation,
      captureScope: kind === "host-route" ? { kind, hostRouteId: selectedRoute!.routeId } : { kind, ...(kind === "apps" ? { appIds: apps } : {}) }, serviceIds, authority: preparationAuthority,
    }, request.requestId));
    if (value && owner.current.mounted && owner.current.revision === visit) { setEdited(false); setManualPreparation(false); }
  }
  useEffect(() => {
    if (iosSimulator || kind === "host-route" || kind === "explicit-proxy" || !automatic || edited || disabled || !canPrepare || capture && ["preparing", "closing", "unresolved"].includes(capture.state)) return;
    if (prepared.current.has(preparationKey)) return;
    void prepare();
  }, [automatic, edited, disabled, canPrepare, matching, key, session.generation, kind, requestedApps, environment, hostRouteCapture, authority.kind, iosSimulator]);
  async function readOriginal() {
    if (!pending || !online || busy) return;
    const original = pending;
    const visit = owner.current.revision;
    setBusy(true); setError("");
    await perform(async () => {
      const result = await readOriginalRequest(original);
      // A settled receipt ends request uncertainty. Its Session payload is
      // historical; read the current scope instead of restoring an old grant.
      localStorage.removeItem(storageKey);
      if (owner.current.mounted && owner.current.revision === visit) {
        setPending(null);
        if (result.error?.code) setError(result.error.message);
        const current = await readCurrentSession();
        if (owner.current.mounted && owner.current.revision === visit) adopt(current);
      }
      return result;
    });
    if (owner.current.mounted && owner.current.revision === visit) setBusy(false);
  }
  return <section className="capture-controls" aria-label="准备网络会话">
    <h3>{deviceLabel(device, session.deviceId || "独立电脑客户端")} · 网络接入</h3>
    <NetworkCaptureStatus session={session} device={device} />
    {preparedRoute && <HostRouteServerTrust route={preparedRoute} />}
    {!session.deviceId && <p>此会话只开启独立代理。设备权限准备需要明确关联设备；电脑客户端按当前代理地址自行接入。</p>}
    {environment && <>
      <dl className="capture-facts">
        <div><dt>{kind === "host-route" || iosSimulator ? "所选接入方式" : "平台默认接入方式"}</dt><dd>{kind === "explicit-proxy" ? "客户端显式 HTTP 代理连接" : kind === "host-route" ? "已拥有的设备反向路由（显式选择）" : kind === "shared-host" ? "Mac 共享系统 HTTP(S) 代理（明确选择）" : iosSimulator && kind === "apps" ? captureModes["transparent-proxy"] : captureModes[environment.captureMode]}</dd></div>
        <div><dt>产品支持的准备范围</dt><dd>{capturePreparationAvailable(environment) ? capturePreparationScopes(environment).map(value => scopes[value]).join("、") : "暂无可用范围"}</dd></div>
      </dl>
      {kind !== "explicit-proxy" && environment.captureErrorCode && <p role="status" className="warning-text">平台默认接入方式（{captureModes[environment.captureMode]}）配置或就绪错误：<code>{environment.captureErrorCode}</code>。默认方式尚未就绪；已拥有的反向路由仍按实际清单、范围批准和接入事实独立核对。</p>}
      {!preparationAvailable && <p role="status" className="warning-text">当前设备接入暂不可用，不能准备新的抓包。已有会话仍可读取结果并收尾。</p>}
    </>}
    {kind === "shared-host" && <p>此范围会修改所选 Mac 网络连接的 HTTP(S) 系统代理，结束或原事务退出后按完整原值恢复；不需要填写 IP 或端口。请先检查准备后的完整配置，再明确批准。它只用于手工抓包与 Mock。</p>}
    {kind === "explicit-proxy" && <p>客户端须已支持显式 HTTP 代理，并使用当前会话或尝试提供的端点。此模式只捕获该端点的真实连接；范围批准后可开始 Run，实际请求仍须流量证据。不修改系统网络配置。</p>}
    {environment?.hostRouteAvailable && preparationAuthority.kind === "definition" && <p className="muted">冻结目标可使用明确选择的原反向路由。请手工选择并准备路由范围，再按读回范围批准；准备不会自动选择路由、授权或启用捕获。</p>}
    {kind !== "host-route" && kind !== "explicit-proxy" && environment?.limitations.map((item, index) => <p className="warning-text" key={index}>{item}</p>)}
    {session.owner.kind === "manual" && session.deviceId && session.state === "active" && <>
      {preparationAvailable && !matching && <p>可为{authority.kind === "definition" ? "本次冻结目标" : "手工联调"}准备接入。批准仅绑定本会话、设备及所示范围。</p>}
      {manualPreparation && <div>
        <p role="status">将为手工捕获主体 <code>{manualPrincipalId}</code> 准备新范围。准备成功后替换当前冻结目标的捕获范围；新范围仍需明确批准。</p>
        <button type="button" disabled={disabled} onClick={() => { setManualPreparation(false); setEdited(false); }}>保留原已准备范围</button>
      </div>}
      {(!matching || edited) && environment && <div className="capture-proposal">
        <label>请求范围<select aria-label="请求捕获范围" value={kind} disabled={disabled || !preparationAvailable} onChange={event => { setRequestedKind(event.target.value as NetworkCaptureScope["kind"]); setEdited(true); }}>
          <option value="">选择实际支持的范围</option>{available.map(value => <option value={value} key={value} disabled={value === "shared-host" && preparationAuthority.kind !== "manual"}>{scopes[value]}{value === "shared-host" ? "（仅手工联调）" : ""}</option>)}
        </select></label>
        {kind === "apps" && <label>允许捕获的 App（每行一个）<textarea aria-label="允许捕获的 App" value={requestedApps} disabled={disabled || !preparationAvailable} onChange={event => { setRequestedApps(event.target.value); setEdited(true); }} /></label>}
        {kind === "host-route" && <section aria-label="选择已拥有的设备反向路由">
          <label>已就绪的反向路由<select aria-label="路由捕获范围" value={requestedHostRouteId} disabled={disabled || routeInventory?.loading || !environment.hostRouteAvailable} onChange={event => { setRequestedHostRouteId(event.target.value); setEdited(true); }}>
            <option value="">明确选择此会话设备的路由</option>
            {routes.map(route => <option key={route.routeId} value={route.routeId}>{route.routeId} · {route.deviceAddress} → {route.hostAddress}</option>)}
            {requestedHostRouteId && !selectedRoute && <option value={requestedHostRouteId}>原所选路由当前不在匹配清单中</option>}
          </select></label>
          {routeInventory?.key === routeKey && routeInventory.loading && <p role="status">正在读取当前设备的路由清单…</p>}
          {routeInventory?.key === routeKey && routeInventory.error && <p role="alert">路由清单读取失败：{routeInventory.error}</p>}
          {routeInventory?.key === routeKey && !routeInventory.loading && !routeInventory.error && !routes.length && <p role="status">当前没有与此设备身份及现有路由记录匹配的已就绪反向路由。请先在设备服务中建立所需路由，再刷新接入环境。</p>}
          {selectedRoute && <>
            <p>仅此路由：<code>{selectedRoute.routeId}</code> · 设备地址 <code>{selectedRoute.deviceAddress}</code> · 本机目标 <code>{selectedRoute.hostAddress}</code></p>
            <HostRouteServerTrust route={selectedRoute} />
          </>}
          <p>仅捕获此路由在本次采集接入启用后建立的新连接，旧连接不自动纳入；不证明 App UID 归属，不改写 App 请求，不修改这台 Mac 的网络配置。路由就绪不证明已有流量或 TLS 信任。</p>
        </section>}
        {(!automatic || iosSimulator || edited ||  kind === "host-route" || kind === "explicit-proxy") && <button type="button" disabled={disabled || !canPrepare} onClick={() => void prepare()}>{manualPreparation ? "准备手工捕获范围" : "准备设备流量接入"}</button>}
        {edited && <p role="status">范围已修改，请先准备新范围，再按引擎读回的范围批准。</p>}
        {automatic && preparationAvailable && !canPrepare && <p className="warning-text">请补齐实际支持的范围、App 或所选路由；iOS 模拟器、路由捕获与客户端显式代理须点击按钮明确准备，尚未发起运行。</p>}
      </div>}
      {capture && authorityMatches && !edited && <>
        <div className="capture-authorization" aria-label="本次网络权限范围">
          <strong>{authority.kind === "definition" ? "此冻结目标的网络权限" : "手工网络权限"}</strong>
          <p>请求范围：{scopes[capture.scope.requested.kind]}{capture.scope.requested.appIds?.length ? ` · ${capture.scope.requested.appIds.join("、")}` : ""}{capture.scope.requested.hostRouteId ? <> · <code>{capture.scope.requested.hostRouteId}</code></> : null}</p>
          <p>影响资源：{capture.scope.resourceKeys.map(resource => resource === "host-proxy" ? "这台 Mac 的共享系统代理（影响其他使用系统代理的应用）" : resource.startsWith("device-capture:") ? deviceLabel(device, session.deviceId) : resource).join("、")}</p>
          {!!capture.scope.serviceIds.length && <p>网络连接：{capture.scope.serviceIds.map(id => { const service = environment?.hostProxy?.services.find(item => item.id === id); return service ? `${service.name} · ${service.interface}` : "原授权网络连接（名称待当前环境核对）"; }).join("、")}</p>}
          {hostRouteCapture
            ? hostRouteDefinition
              ? <p>允许引擎：为此冻结目标借用所选路由，每次尝试核验真实 App 生命周期并建立独立采集接入，收尾时关闭本次接入并归还原手工会话。原手工范围仅在原批准仍有效时恢复。批准仅绑定此会话、设备、路由和冻结目标；范围变化会重新要求确认。</p>
              : <p>允许引擎：将本次手工采集接入所选路由，并在结束时切离本次采集接入。批准仅绑定此手工会话、设备和路由；范围变化会重新要求确认。</p>
            : <p>允许引擎：{capture.scope.operations.map(operation => operations[operation]).join("、")}。同一会话和冻结目标的批量尝试复用此批准；范围变化会重新要求确认。</p>}
          {!matching && <p role="status" className="warning-text">已准备范围的设备身份或连接代次与当前设备不一致；请先重新准备并核对范围，再批准。</p>}
          {currentCaptureAvailable && !approvedPreparationPending && !systemConsentPending && (!granted || needsSystemAuthorization) && <button type="button" className="primary" disabled={disabled || !matching || !["authorization_required", "ready"].includes(capture.state)} onClick={() => {
            const request = requestReference("network.authorize", workspace);
            void mutate(request, () => call("network.authorize", workspace, { sessionId: session.sessionId, expectedGeneration: session.generation, scopeHash: capture.scopeHash, ...(capture.facts.hostProxyConfiguration ? { configurationPlanHash: capture.facts.hostProxyConfiguration.plan.hash } : capture.facts.iosPacketTunnelPlan ? { configurationPlanHash: capture.facts.iosPacketTunnelPlanHash } : {}) }, request.requestId));
          }}>{capture.facts.hostProxyConfiguration ? "批准此 Mac 共享代理配置与结束后恢复" : capture.facts.iosPacketTunnelPlan ? "批准此 iPhone Agent 连接与结束后恢复" : hostRouteCapture ? hostRouteDefinition ? "批准此冻结目标的路由捕获范围" : granted ? "核对此路由接入" : "批准此路由的新连接捕获范围" : explicitProxy ? granted ? "核对此代理接入" : "批准此代理捕获范围" : granted ? "完成必要系统授权" : "批准此范围并完成必要系统授权"}</button>}
          {preparationAvailable && (approvedPreparationPending ? <p role="status">{hostRouteCapture ? hostRouteDefinition ? "此冻结目标的路由范围已批准，正在核对原路由准备；实际捕获由 Run 的各次尝试独立接入，此操作不请求 VPN 系统权限。" : "此路由范围已批准，正在接入所选路由。此操作不请求 VPN 系统权限；请读取当前路由接入事实。" : explicitProxy
            ? "此代理范围已批准，正在核对代理路由与监听；可点击“核对代理路由与捕获状态”读取当前事实。"
            : awaitingHarmonyConsentUI
            ? "范围已批准，正在等手机发起系统 VPN 请求。请解锁鸿蒙手机；若出现 VPN 连接请求，点允许，然后核对原授权。"
            : "此范围已批准，授权请求已接受；设备许可或接入仍在处理中。如果设备显示系统授权提示，请先完成，再点击“核对系统授权与当前接入”继续已有准备。系统权限与实际接入以当前读回事实为准。"}</p>
            : granted && <p>{hostRouteCapture ? hostRouteDefinition ? "此冻结目标的原路由范围已批准；准备就绪不代表已启用捕获，实际接入、流量与证书信任分别读回。" : "此路由的新连接范围已批准；接入、真实流量与证书信任分别读回。" : explicitProxy ? "此代理范围已批准；代理路由与监听、真实请求捕获以各自的读回事实为准。" : "此范围已批准；系统权限以当前读回事实为准。"}</p>)}
          {ready && <p role="status">{capture.scope.requested.kind === "shared-host" ? "Mac 共享系统代理已准备，可继续手工抓包与 Mock；实际流量和 TLS 接受情况须独立证据。Run 不会借用这个共享范围。" : hostRouteCapture ? hostRouteDefinition ? "此冻结目标的路由范围已准备就绪，可开始 Run；此时尚未启用捕获。每次尝试由引擎独立接入，新连接流量与各观察窗口的结果仍须实际证据，不证明 App UID 归属或 TLS 信任。" : "所选路由的捕获接入已就绪，可继续手工联调；新连接流量与各观察窗口的结果仍须实际证据，路由接入不证明 App UID 归属或 TLS 信任。" : explicitProxy
            ? "代理路由与监听已就绪，可开始普通 Run；运行中的首个正常 App 请求自然提供流量证明。每个观察窗口的捕获结果仍以该窗口的实际流量证据为准。"
            : capture.facts.permission === "unknown"
            ? "此冻结目标的网络范围已批准，可开始运行准备；系统 VPN 权限与实际接入仍待核验。引擎会在 App 操作前确认必要系统授权和 VPN 连接，未通过则记录该设备准备失败。"
            : "网络准备可继续；每台设备执行前引擎仍会核对冻结 App、设备身份和完整权限。"}</p>}
        </div>
      </>}
      {matching && !edited && <button type="button" disabled={disabled || !preparationAvailable} onClick={() => {
        setRequestedKind(capture!.scope.requested.kind); setRequestedHostRouteId(capture!.scope.requested.hostRouteId ?? ""); setRequestedApps(capture!.scope.requested.appIds?.join("\n") ?? ""); setEdited(true);
      }}>调整本次捕获范围</button>}
      {manualPrincipalId && authority.kind === "definition" && !manualPreparation && <button type="button" disabled={disabled || !capturePreparationAvailable(environment)} onClick={() => {
        setRequestedKind(capture?.scope.requested.kind ?? ""); setRequestedHostRouteId(capture?.scope.requested.hostRouteId ?? ""); setRequestedApps(capture?.scope.requested.appIds?.join("\n") ?? appIds.join("\n"));
        setManualPreparation(true); setEdited(true);
      }}>改为手工捕获准备</button>}
      <div className="actions">
        <button type="button" disabled={disabled || !currentCaptureAvailable || edited || !capture} onClick={() => {
          const request = requestReference("network.verify", workspace);
          void mutate(request, () => call("network.verify", workspace, { sessionId: session.sessionId }, request.requestId));
        }}>{hostRouteCapture ? hostRouteDefinition ? "核对冻结目标范围与原路由" : "核对所选路由接入与流量事实" : explicitProxy ? "核对代理路由与捕获状态" : "核对系统授权与当前接入"}</button>
        <button type="button" disabled={!online || busy || !capture} onClick={() => void perform(async () => {
          const requestedScope = scopeKey, visit = owner.current.revision;
          const value = await call("network.materials", workspace, { sessionId: session.sessionId });
          if (owner.current.mounted && owner.current.revision === visit && displayedScope.current === requestedScope) setMaterials({ scope: requestedScope, value });
        })}>查看必要接入材料</button>
        <button type="button" disabled={!online || busy} onClick={() => setRevision(value => value + 1)}>刷新接入环境</button>
      </div>
    </>}
    {closable && session.state === "active" && <>
      {hostRouteCapture && <p>结束会话只关闭本次路由采集接入；反向路由本身由设备路由管理独立核对。不会把此路由历史连接视为已捕获，也不会修改 App 或 Mac 网络配置。</p>}
      <button type="button" className="danger" disabled={disabled} onClick={() => void closeSession()}>{hostRouteCapture || explicitProxy ? "结束此捕获会话" : "结束会话并归还原配置"}</button>
    </>}
    {sourceControls && <section aria-label="采集源退出与会话收尾">
      <h4>{sourceTermination ? "完成原会话收尾" : "采集无法正常结束时"}</h4>
      <p>{sourceTermination
        ? "原采集源已终止。请在“设备与 App”重新准备此设备，再继续收尾；继续操作只使用已记录的原采集源，不会终止新的设备连接。"
        : "可以终止本会话对应的 Vilox 采集与控制程序。这会断开该设备的控制连接；旧停止操作和系统授权的未知记录会保留。随后需要在“设备与 App”重新准备设备，再回来完成收尾。"}</p>
      {sourceSelection ? <details><summary>{sourceTermination ? "已终止的原采集源" : "本次将终止的采集源"}</summary>
        <dl><dt>设备</dt><dd><code>{session.deviceId}</code></dd>
          <dt>原配置来源接入 ID</dt><dd><code>{sourceSelection.preparationId}</code></dd>
          <dt>{sourceTermination ? "原终止请求连接代次" : "当前控制连接代次"}</dt><dd><code>{sourceSelection.connectionGeneration}</code></dd></dl>
      </details> : <p role="status" className="warning-text">{sourceReadError || (sourceReading ? "正在读取当前接入已冻结的配置来源。" : "尚未核对当前接入的原配置来源，不能推断或终止采集源。")}</p>}
      {sourceTermination && !sourceContinuationReady && <p role="status">等待同一设备重新准备完成；尚未自动重连或完成收尾。</p>}
      <button type="button" className="danger" disabled={unavailable || !sourceSelection || !!sourceTermination && !sourceContinuationReady} onClick={() => {
        if (sourceSelection) void closeSession(sourceSelection, sourceKey);
      }}>{sourceTermination ? "继续完成原会话收尾" : "终止本会话采集源"}</button>
    </section>}
    {session.state !== "active" && <button type="button" disabled={!online || busy} onClick={() => void perform(async () => {
      const sessions = await call("network.status", workspace, {});
      const current = sessions.find(item => item.sessionId === session.sessionId);
      if (!current) throw new Error("当前清单未包含原网络会话，归还状态未确认。");
      if (owner.current.mounted) adopt(current);
    })}>读取当前归还状态</button>}
    {pending && <div role="alert"><p>原网络操作响应未确认。只读取原请求，不重新申请或重复系统操作。</p><button type="button" disabled={!online || busy} onClick={() => void readOriginal()}>读取原网络操作结果</button><details><summary>原请求定位信息</summary><code>{pending.method} · {pending.requestId}</code></details></div>}
    {error.includes("IOS_HOST_PROXY_MAC_CA_NOT_TRUSTED") && <p role="status">尚未更改 Mac 系统代理：Mac 未信任此监听器的 CA。请点击“查看必要接入材料”，核对并下载 ca.cer，在“钥匙串访问”中安装到当前用户登录钥匙串并为 SSL 明确设置信任，然后重新批准原准备。此操作不等于模拟器或目标 App 已接受 HTTPS。</p>}
    {(error || locatorError) && <p role="alert">{error || locatorError}</p>}
    {capture && materials?.scope === scopeKey && <CaptureMaterials key={scopeKey} value={materials.value} hostRoute={hostRouteCapture} />}
  </section>;
}

export function TaskNetworkPreparation({ workspace, definitionHash, devices, deviceIds, sessions, selected, onSelect, online, perform, deviceApps, frozenApps = false, onReady, emptyDeviceHint }: {
  workspace: string; definitionHash: string; devices: Device[]; deviceIds: string[]; sessions: NetworkSession[];
  selected: Record<string, string>; onSelect: (deviceId: string, sessionId: string) => void;
  online: boolean; perform: Perform; deviceApps: Record<string, string>; frozenApps?: boolean; onReady: (ready: boolean, partial: boolean) => void;
  emptyDeviceHint?: string;
}) {
  const [received, setReceived] = useState<Record<string, NetworkSession>>({});
  const [confirmed, setConfirmed] = useState<Record<string, string>>({});
  const [blocked, setBlocked] = useState<Record<string, boolean>>({});
  const [availability, setAvailability] = useState<Record<string, boolean>>({});
  const captureKey = (session: NetworkSession) => JSON.stringify([session.generation, session.capture?.scopeHash, session.owner, session.capture?.scope.deviceIdentity, session.capture?.scope.bootIdentity, session.capture?.scope.connectionGeneration]);
  useEffect(() => setReceived({}), [sessions]);
  const authority: NetworkCaptureAuthority = { kind: "definition", definitionHash };
  const chosen = deviceIds.flatMap(deviceId => {
    const sessionId = selected[deviceId];
    if (!sessionId) return [];
    const session = received[sessionId] ?? sessions.find(item => item.workspaceId === workspace && item.sessionId === sessionId);
    return [{ deviceId, session }];
  });
  const legal = !!definitionHash && chosen.every(({ deviceId, session }) => session?.deviceId === deviceId && session.state === "active" && session.owner.kind === "manual" &&
    !blocked[session.sessionId] && (availability[session.sessionId] === false ||
      (!frozenApps || session.capture?.scope.requested.kind !== "apps" || !!deviceApps[deviceId]) && (!session.capture?.scopeHash || session.capture.scope.authority.kind !== "definition" || captureAuthorityMatches(session, authority))));
  const lanes = deviceIds.map(deviceId => {
    const device = devices.find(item => item.deviceId === deviceId);
    const session = chosen.find(item => item.deviceId === deviceId)?.session;
    const executable = !!device && !device.fenced && !device.holdId && !device.activeInputId && device.control?.status === "connected" && device.readiness.program?.status === "ready" &&
      (!selected[deviceId] || !!session && availability[session.sessionId] && confirmed[session.sessionId] === captureKey(session) && captureReady(session, authority, device));
    return { deviceId, executable, hostRoute: executable && session?.capture?.scope.requested.kind === "host-route", explicitProxy: executable && session?.capture?.scope.requested.kind === "explicit-proxy", permissionUnconfirmed: executable && session?.capture?.facts.permission === "unknown" };
  });
  const ready = legal && lanes.some(lane => lane.executable);
  const partial = ready && lanes.some(lane => !lane.executable);
  useEffect(() => { onReady(ready, partial); }, [ready, partial, onReady]);
  return <section aria-label="运行前网络准备">
    <h3>本次使用的网络会话</h3>
    <p className="muted">只接入明确选择的会话。引擎在每次尝试中自动切换，在收尾后归还原会话及配置；同一会话和冻结目标的批准可复用。</p>
    {deviceIds.map(deviceId => {
      const available = sessions.filter(session => session.workspaceId === workspace && session.deviceId === deviceId && session.state === "active" && session.owner.kind === "manual");
      return <label key={deviceId}>{deviceLabel(devices.find(device => device.deviceId === deviceId), deviceId)} 的网络
        <select aria-label={deviceLabel(devices.find(device => device.deviceId === deviceId), deviceId) + " 的网络会话"} value={selected[deviceId] ?? ""} disabled={!online} onChange={event => onSelect(deviceId, event.target.value)}>
          <option value="">不接入已有会话</option>
          {available.map(session => <option value={session.sessionId} key={session.sessionId}>{session.address}</option>)}
          {selected[deviceId] && !available.some(session => session.sessionId === selected[deviceId]) && <option value={selected[deviceId]}>原会话当前不可用，请核查或重新选择</option>}
        </select>
      </label>;
    })}
    {frozenApps && definitionHash && chosen.filter(({ deviceId }) => !deviceApps[deviceId]).map(({ deviceId }) => <p key={deviceId} role="status" className="warning-text">
      {deviceLabel(devices.find(device => device.deviceId === deviceId), deviceId)}：此冻结目标没有声明 App。需要按 App 捕获的平台须先补充项目 App 后重新准备目标，或明确取消此网络会话选择；不会沿用另一目标的 App。
    </p>)}
    {chosen.map(({ deviceId, session }) => session && definitionHash ? <NetworkCaptureControls
      key={workspace + ":" + definitionHash + ":" + session.sessionId} workspace={workspace} session={session} devices={devices}
      online={online} perform={perform} authority={authority} appIds={deviceApps[deviceId] ? [deviceApps[deviceId]] : frozenApps ? [] : session.capture?.scope.requested.appIds ?? []}
      automatic onBlocked={value => setBlocked(before => before[session.sessionId] === value ? before : { ...before, [session.sessionId]: value })}
      onAvailability={value => setAvailability(before => before[session.sessionId] === value ? before : { ...before, [session.sessionId]: value })} onChange={value => {
        setReceived(before => ({ ...before, [value.sessionId]: value }));
        setConfirmed(before => ({ ...before, [value.sessionId]: captureKey(value) }));
      }} />
      : !session ? <p role="alert" key={deviceId}>原网络会话没有出现在当前项目清单中；尚未发起运行。</p> : null)}
    {lanes.map(lane => <p key={lane.deviceId} role="status">{deviceLabel(devices.find(device => device.deviceId === lane.deviceId), lane.deviceId)}：{lane.executable ? lane.hostRoute ? "冻结目标的路由范围已准备就绪，可开始 Run；每次尝试独立接入，此路由的新连接按实际流量证据判定" : lane.explicitProxy ? "代理路由与监听已就绪，可开始普通 Run；各观察窗口按实际流量证据判定" : lane.permissionUnconfirmed ? "可开始运行准备；系统 VPN 权限与实际接入待核验" : "已具备执行条件" : "尚未就绪；运行时保留此设备，并在报告中记录实际准备结果"}</p>)}
    {!deviceIds.length && emptyDeviceHint ? <p role="status">{emptyDeviceHint}</p>
      : !ready && <p role="status" className="warning-text">先完成至少一台设备的准备；范围或会话选择不一致时请核查上方信息。尚未发起运行。</p>}
    {partial && <p className="warning-text">部分设备尚未就绪。可继续本次任务；全部所选设备保留在报告中，未就绪端不会被当作完成。</p>}
  </section>;
}
