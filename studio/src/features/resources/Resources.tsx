import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  Boxes,
  CircleX,
  Database,
  ExternalLink,
  FileCode2,
  Link2,
  Plus,
  RefreshCw,
  Search,
  TriangleAlert,
} from "lucide-react";
import { useStudio } from "../../StudioContext";
import type {
  CatalogPlan,
  ResourceBinding,
} from "../../generated/protocol";
import {
  Badge,
  Button,
  Dialog,
  Drawer,
  EmptyState,
  Field,
  Input,
  Select,
  Skeleton,
  toast,
} from "../../ui";
import { planActionLabel, versionPolicyLabel } from "../catalog-plan";
import { repositoryUrl, safeExternalUrl } from "../plugins/market";
import { PublishWizard } from "../publish/PublishWizard";
import {
  applyResourcePlan,
  bindingFor,
  loadResources,
  mountResource,
  planUnmountResource,
  resourceAliases,
  resourceViews,
  resourcePlanBlockers,
  type ResourceCheck,
  type ResourceKind,
  type ResourceSnapshot,
  type ResourceVersionPolicy,
  type ResourceView,
} from "./api";
import "../../styles/catalog.css";
import "./resources.css";

function messageOf(reason: unknown) {
  return reason instanceof Error ? reason.message : String(reason);
}

function emptySnapshot(workspaceId = ""): ResourceSnapshot {
  return {
    workspaceId,
    generatedFrom: "",
    resources: [],
    problems: [],
    checks: [],
  };
}

function kindLabel(kind: ResourceKind) {
  if (kind === "unknown") return "资源";
  if (kind === "code") return "代码";
  if (kind === "protocol") return "协议";
  if (kind === "knowledge") return "知识";
  if (kind === "protobuf-descriptor-set") return "协议描述符";
  if (kind === "mock-rules") return "Mock 规则";
  if (kind === "dataset") return "数据集";
  return kind;
}

function resourcePolicyLabel(resource: ResourceView, policy: ResourceVersionPolicy) {
  return resource.inline ? "固定内容" : versionPolicyLabel[policy];
}

function isFullCommit(value: string) {
  return /^(?:[0-9a-f]{40}|[0-9a-f]{64})$/i.test(value);
}

function shortRevision(value?: string) {
  if (!value) return "";
  return value.replace(/^sha256:/, "").slice(0, 10);
}

function checkLabel(status: ResourceCheck["status"]) {
  if (status === "current") return "已是最新";
  if (status === "update") return "有更新";
  if (status === "removed") return "来源已移除";
  return "检查异常";
}

function checkTone(status: ResourceCheck["status"]): "ok" | "warn" | "err" {
  if (status === "current") return "ok";
  if (status === "update") return "warn";
  return "err";
}

function policyExplanation(
  resource: ResourceView,
  policy: ResourceVersionPolicy,
) {
  if (resource.inline) {
    return "内联资源固定使用清单中的内容，Engine 在挂载时计算 sha256 内容摘要，运行时读取该固定内容。";
  }
  if (policy === "fixed") {
    return "挂载时校验并绑定填写的完整提交（40 或 64 位 SHA）；每次新运行和历史复跑都读取该固定提交。";
  }
  if (policy === "track-branch") {
    return resource.source.branch
      ? `挂载时解析分支 ${resource.source.branch} 并记录当时修订；每次新运行按该分支重新解析，目录资源取影响该目录的提交。`
      : "挂载和每次新运行都解析仓库默认分支；目录资源取影响该目录的提交。";
  }
  return "挂载时不固定提交；每次运行准备时从本次被测构建的资源映射解析提交，缺少映射会阻断运行。";
}

function repositoryLabel(repository: string) {
  if (!repository) return "未声明来源";
  if (/^ssh:\/\//i.test(repository.trim())) {
    try {
      const { host, pathname } = new URL(repository);
      return host ? host + pathname : "来源地址不可用";
    } catch {
      return "来源地址不可用";
    }
  }
  const url = safeExternalUrl(repositoryUrl(repository));
  if (!url) return "来源地址不可用";
  return repository.split(/[?#]/, 1)[0];
}

function resourceIcon(kind: ResourceKind) {
  if (kind === "protocol") return Link2;
  if (kind === "code") return FileCode2;
  if (kind === "dataset") return Database;
  return Boxes;
}

function bindingPolicies(bindings: ResourceBinding[]) {
  return [...new Set(bindings.map(binding => binding.versionPolicy))];
}

function resourceStatus(resource: ResourceView) {
  if (resource.bindings.length) return "已挂载";
  return resource.installed ? "已选用" : "未挂载";
}

function resourcePolicySummary(resource: ResourceView) {
  if (!resource.bindings.length) {
    if (resource.installed) return "无绑定";
    return resourcePolicyLabel(resource, resource.defaultVersionPolicy);
  }
  const policies = bindingPolicies(resource.bindings);
  if (policies.length === 1) return resourcePolicyLabel(resource, policies[0]);
  return `${policies.length} 种策略`;
}

function bindingRevisionLabel(binding: ResourceBinding) {
  if (binding.resolvedRevision) return shortRevision(binding.resolvedRevision);
  return binding.versionPolicy === "follow-build" ? "待构建解析" : "待解析";
}

function mountedRevisionSummary(resource: ResourceView) {
  const revisions = new Set<string>();
  let pendingFollowBuild = false;
  for (const binding of resource.bindings) {
    if (binding.resolvedRevision) revisions.add(binding.resolvedRevision);
    else if (binding.versionPolicy === "follow-build") pendingFollowBuild = true;
  }
  if (revisions.size === 0) return pendingFollowBuild ? "待构建解析" : "待解析";
  if (revisions.size === 1) return shortRevision([...revisions][0]);
  return `${revisions.size} 个版本`;
}

function mountedRevisionTitle(resource: ResourceView) {
  const revisions = [...new Set(
    resource.bindings
      .map(binding => binding.resolvedRevision)
      .filter((value): value is string => Boolean(value)),
  )];
  if (revisions.length > 0) return revisions.join("\n");
  return resource.bindings.some(binding => binding.versionPolicy === "follow-build")
    ? "待构建解析"
    : "待解析";
}

function matches(resource: ResourceView, query: string) {
  const needle = query.trim().toLowerCase();
  if (!needle) return true;
  return [
    resource.id,
    resource.name,
    resource.description,
    kindLabel(resource.kind),
    resourcePolicyLabel(resource, resource.defaultVersionPolicy),
    resourcePolicySummary(resource),
    resource.entry.sourceId,
    resource.source.repository,
    resource.source.directory,
    ...resourceAliases(resource),
    ...resource.references.flatMap((reference) => [
      reference.title,
      reference.path,
    ]),
    ...resource.bindings.flatMap((binding) => [
      binding.input,
      binding.resolvedRevision || "",
      versionPolicyLabel[binding.versionPolicy],
    ]),
    resource.check?.reason || "",
  ].some((value) => value.toLowerCase().includes(needle));
}

function resourceKey(resource: ResourceView) {
  return `${resource.entry.sourceId}/${resource.id}`;
}

function mountDrafts(resource?: ResourceView) {
  if (!resource) return [];
  if (!resource.bindings.length) {
    return [{ input: resource.id, policy: resource.defaultVersionPolicy, fixedRevision: "" }];
  }
  return resource.bindings.map(binding => ({
    input: binding.input,
    policy: binding.versionPolicy,
    fixedRevision: binding.versionPolicy === "fixed" ? binding.resolvedRevision ?? "" : "",
  }));
}

function ResourceRow({
  resource,
  onDetail,
  onMount,
  onUnmount,
}: {
  resource: ResourceView;
  onDetail: () => void;
  onMount: () => void;
  onUnmount: () => void;
}) {
  const Icon = resourceIcon(resource.kind);
  const mounted = resource.bindings.length > 0;
  const aliases = resourceAliases(resource);
  const aliasText = aliases.length <= 2
    ? aliases.join("、") || "无"
    : `${aliases.slice(0, 2).join("、")} +${aliases.length - 2}`;
  const revisionSummary = mountedRevisionSummary(resource);
  const hasUpdate = resource.check?.status === "update";
  return (
    <article className={"catalog-row" + (mounted ? " is-mounted" : "")}>
      <span className="catalog-row-icon" aria-hidden="true">
        <Icon size={17} strokeWidth={1.75} />
      </span>
      <div className="catalog-row-main">
        <div className="catalog-row-title">
          <strong>{resource.name}</strong>
          <Badge tone="muted">{kindLabel(resource.kind)}</Badge>
          <Badge tone="info">{resourcePolicySummary(resource)}</Badge>
          <Badge tone={mounted ? "ok" : "muted"}>
            {resourceStatus(resource)}
          </Badge>
          {resource.check && resource.check.status !== "current" && (
            <Badge
              tone={checkTone(resource.check.status)}
              title={resource.check.reason}
            >
              {checkLabel(resource.check.status)}
            </Badge>
          )}
        </div>
        <p className="catalog-row-description">
          {resource.description || "来源未提供说明"}
        </p>
        <div className="catalog-row-meta">
          <span
            className="catalog-row-source"
            title={`${resource.entry.sourceId} · ${repositoryLabel(resource.source.repository)}`}
          >
            {resource.entry.sourceId} · {repositoryLabel(resource.source.repository)}
          </span>
          <span className="catalog-dot" aria-hidden="true" />
          <span>别名 <code title={aliases.join("、")}>{aliasText}</code></span>
          <span className="catalog-dot" aria-hidden="true" />
          <span>
            目录{" "}
            <code title={resource.entry.revision}>
              {shortRevision(resource.entry.revision) || "未声明"}
            </code>
          </span>
          {mounted && (
            <>
              <span className="catalog-dot" aria-hidden="true" />
              <span>
                挂载{" "}
                <code title={mountedRevisionTitle(resource)}>
                  {revisionSummary}
                </code>
              </span>
            </>
          )}
          {resource.references.length > 0 && (
            <>
              <span className="catalog-dot" aria-hidden="true" />
              <span>{resource.references.length} 个文件</span>
            </>
          )}
        </div>
      </div>
      <div className="catalog-row-side">
        <Button variant="ghost" size="sm" onClick={onDetail}>
          详情
        </Button>
        {resource.installed && (
          <Button variant="ghost" size="sm" onClick={onUnmount}>
            取消挂载
          </Button>
        )}
        <Button
          variant="secondary"
          size="sm"
          onClick={onMount}
          disabledReason={resource.source.permission !== "readable" ? "资源来源不可用" : undefined}
        >
          {hasUpdate
            ? "更新"
            : mounted
              ? (resource.inline ? "重新挂载" : "调整版本")
              : "挂载"}
        </Button>
      </div>
    </article>
  );
}

function MountDialog({
  resource,
  workspace,
  workspaceName,
  onClose,
  onRefresh,
}: {
  resource?: ResourceView;
  workspace: string;
  workspaceName: string;
  onClose: () => void;
  onRefresh: () => void;
}) {
  const [drafts, setDrafts] = useState(() => mountDrafts(resource));
  const [index, setIndex] = useState(0);
  const draft = drafts[index];
  const policy = draft?.policy;
  const fixedRevision = draft?.fixedRevision ?? "";
  function editDraft(change: Partial<typeof draft>) {
    setDrafts(current => current.map((value, i) =>
      i === index ? { ...value, ...change } : value
    ));
  }
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const bindingsKey = resource?.bindings
    .map(binding =>
      `${binding.input}:${binding.versionPolicy}:${binding.resolvedRevision ?? ""}`
    )
    .join("|") ?? "";

  useEffect(() => {
    if (!resource) return;
    setDrafts(mountDrafts(resource));
    setIndex(0);
    setBusy(false);
    setError("");
  }, [
    resource?.entry.sourceId,
    resource?.id,
    resource?.entry.revision,
    bindingsKey,
    workspace,
  ]);

  const updating = Boolean(resource && resource.bindings.length > 0);
  const invalidCommit = !resource?.inline && drafts.find(value =>
    value.policy === "fixed" && !isFullCommit(value.fixedRevision.trim())
  );

  async function submit() {
    if (!resource || !workspace || busy || invalidCommit) return;
    setBusy(true);
    setError("");
    try {
      const bindings = drafts.map(value =>
        bindingFor(resource, value.policy, value.fixedRevision, value.input)
      );
      await mountResource(workspace, resource, bindings);
      onRefresh();
      toast(updating ? "资源已更新" : "资源已挂载", "ok");
      onClose();
    } catch (reason) {
      setError(messageOf(reason));
    } finally {
      setBusy(false);
    }
  }

  return (
    <Dialog
      open={Boolean(resource)}
      onClose={onClose}
      closeDisabledReason={busy ? "正在挂载资源" : undefined}
      title={
        resource
          ? `${updating ? "更新" : "挂载"} ${resource.name}`
          : "挂载资源"
      }
      footer={
        <>
          <Button variant="secondary" disabled={busy} onClick={onClose}>
            取消
          </Button>
          <Button
            variant="primary"
            disabled={
              busy
              || !workspace
              || Boolean(invalidCommit)
            }
            disabledReason={
              !workspace
                ? "先选择工作区"
                : invalidCommit
                  ? `为 ${invalidCommit.input} 填写 40 或 64 位完整 SHA`
                  : undefined
            }
            onClick={() => void submit()}
          >
            {busy
              ? (updating ? "更新中…" : "挂载中…")
              : (updating ? "更新到工作区" : "挂载到工作区")}
          </Button>
        </>
      }
    >
      {resource && (
        <div className="catalog-detail resource-mount">
          <p className="catalog-detail-description">
            {workspace ? `当前工作区「${workspaceName}」` : "尚未选择工作区"}
            {" · "}{resource.entry.sourceId}{" · "}
            {repositoryLabel(resource.source.repository)}
          </p>
          {workspace && (
            <p className="catalog-muted">
              挂载属于当前工作区，工作区内的应用与运行共用这份资源选择。
            </p>
          )}

          {resource.bindings.length > 0 && (
            <section className="resource-binding-section">
              <div className="resource-binding-head">
                <strong>当前挂载</strong>
                <span className="catalog-muted">
                  {resource.bindings.length} 个绑定 · 更新时保留别名
                </span>
              </div>
              <ul className="resource-binding-list">
                {resource.bindings.map(binding => (
                  <li key={binding.input} className="resource-binding-item">
                    <code>{binding.input}</code>
                    {!resource.inline && (
                      <Badge tone="muted">{versionPolicyLabel[binding.versionPolicy]}</Badge>
                    )}
                    <code title={binding.resolvedRevision}>
                      {bindingRevisionLabel(binding)}
                    </code>
                  </li>
                ))}
              </ul>
            </section>
          )}

          {resource.inline ? (
            <p className="catalog-muted">
              {policyExplanation(resource, "fixed")}无需填写 Git 提交。
            </p>
          ) : (
            <>
              {drafts.length > 1 && (
                <Field label="调整别名">
                  <Select value={index} disabled={busy} onChange={event => setIndex(Number(event.target.value))}>
                    {drafts.map((value, i) => (
                      <option key={value.input} value={i}>{value.input}</option>
                    ))}
                  </Select>
                </Field>
              )}
              <div className="resource-policy-options">
                <label
                  className={
                    "resource-policy-option"
                    + (policy === "fixed" ? " is-selected" : "")
                  }
                >
                  <input
                    type="radio"
                    name="resource-version-policy"
                    value="fixed"
                    checked={policy === "fixed"}
                    disabled={busy}
                    onChange={() => editDraft({ policy: "fixed" })}
                  />
                  <span>
                    <strong>固定提交</strong>
                    <span>{policyExplanation(resource, "fixed")}</span>
                  </span>
                </label>
                <label
                  className={
                    "resource-policy-option"
                    + (policy === "track-branch" ? " is-selected" : "")
                  }
                >
                  <input
                    type="radio"
                    name="resource-version-policy"
                    value="track-branch"
                    checked={policy === "track-branch"}
                    disabled={busy}
                    onChange={() => editDraft({ policy: "track-branch" })}
                  />
                  <span>
                    <strong>跟踪分支</strong>
                    <span>{policyExplanation(resource, "track-branch")}</span>
                  </span>
                </label>
                <label
                  className={
                    "resource-policy-option"
                    + (policy === "follow-build" ? " is-selected" : "")
                  }
                >
                  <input
                    type="radio"
                    name="resource-version-policy"
                    value="follow-build"
                    checked={policy === "follow-build"}
                    disabled={busy}
                    onChange={() => editDraft({ policy: "follow-build" })}
                  />
                  <span>
                    <strong>跟随构建</strong>
                    <span>{policyExplanation(resource, "follow-build")}</span>
                  </span>
                </label>
              </div>
              {policy === "fixed" && (
                <div className="resource-fixed-input">
                  <Field
                    label="完整提交"
                    hint="填写 40 或 64 位完整 SHA（支持 SHA-1 / SHA-256）；固定提交不会随分支变化。"
                  >
                    <Input
                      value={fixedRevision}
                      placeholder="40 或 64 位 Git commit SHA"
                      disabled={busy}
                      onChange={(event) => editDraft({ fixedRevision: event.target.value })}
                    />
                  </Field>
                </div>
              )}
            </>
          )}
          {error && (
            <p className="resource-form-error" role="alert">
              {error}
            </p>
          )}
        </div>
      )}
    </Dialog>
  );
}

function ResourceDetail({
  resource,
  workspaceName,
  onClose,
  onMount,
  onUnmount,
}: {
  resource?: ResourceView;
  workspaceName: string;
  onClose: () => void;
  onMount: () => void;
  onUnmount: () => void;
}) {
  if (!resource) return null;
  const mounted = resource.bindings.length > 0;
  const policies = bindingPolicies(resource.bindings);
  const aliases = resourceAliases(resource);
  const revisionSummary = mountedRevisionSummary(resource);
  const hasUpdate = resource.check?.status === "update";
  const repository = resource.source.repository;
  const link = safeExternalUrl(repositoryUrl(repository));
  return (
    <Drawer
      open
      onClose={onClose}
      title={resource.name}
      width={600}
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>
            关闭
          </Button>
          {resource.installed && (
            <Button variant="ghost" onClick={onUnmount}>
              取消挂载
            </Button>
          )}
          <Button
            variant="primary"
            onClick={onMount}
            disabledReason={resource.source.permission !== "readable" ? "资源来源不可用" : undefined}
          >
            {hasUpdate
              ? "更新到工作区"
              : mounted
                ? (resource.inline ? "重新挂载" : "调整版本策略")
                : "挂载到工作区"}
          </Button>
        </>
      }
    >
      <div className="catalog-detail">
        <p className="catalog-detail-description">
          {resource.description || "来源未提供说明"}
        </p>
        <dl className="catalog-meta">
          <dt>类型</dt>
          <dd><Badge tone="muted">{kindLabel(resource.kind)}</Badge></dd>
          <dt>当前工作区</dt>
          <dd>{workspaceName}</dd>
          <dt>挂载别名</dt>
          <dd>
            {aliases.length ? aliases.map(alias => <code key={alias}>{alias}</code>) : "无"}
            <span className="catalog-muted">
              {mounted ? "保留已有挂载别名" : "新建挂载默认使用资源 ID"}
            </span>
          </dd>
          <dt>来源 ID</dt>
          <dd><code>{resource.entry.sourceId}</code></dd>
          <dt>来源仓</dt>
          <dd><code>{repositoryLabel(repository)}</code></dd>
          <dt>目录</dt>
          <dd><code>{resource.source.directory || "仓库根目录"}</code></dd>
          <dt>分支</dt>
          <dd>
            {resource.inline
              ? "不适用（内联内容）"
              : resource.source.branch || "未声明（跟踪分支时使用仓库默认分支）"}
          </dd>
          <dt>目录修订</dt>
          <dd><code>{resource.entry.revision || "未声明"}</code></dd>
          {resource.installed && (
            <>
              <dt>已装修订</dt>
              <dd><code>{resource.installed.revision}</code></dd>
            </>
          )}
          <dt>已挂载版本</dt>
          <dd>
            <code title={mountedRevisionTitle(resource)}>
              {mounted ? revisionSummary : "未挂载"}
            </code>
          </dd>
          <dt>版本策略</dt>
          <dd><Badge tone="info">{resourcePolicySummary(resource)}</Badge></dd>
          <dt>挂载状态</dt>
          <dd>
            <Badge tone={mounted ? "ok" : "muted"}>
              {resourceStatus(resource)}
            </Badge>
          </dd>
          <dt>检查状态</dt>
          <dd>
            {resource.check ? (
              <>
                <Badge
                  tone={checkTone(resource.check.status)}
                  title={resource.check.reason}
                >
                  {checkLabel(resource.check.status)}
                </Badge>
                {resource.check.reason && (
                  <span className="catalog-muted">{resource.check.reason}</span>
                )}
              </>
            ) : (
              <span className="catalog-muted">
                {mounted ? "尚无检查结果" : "未挂载"}
              </span>
            )}
          </dd>
        </dl>

        {link && (
          <div className="catalog-detail-actions">
            <Button
              variant="ghost"
              icon={<ExternalLink size={14} strokeWidth={1.75} />}
              onClick={() =>
                window.open(
                  link,
                  "_blank",
                  "noopener,noreferrer",
                )
              }
            >
              打开来源
            </Button>
          </div>
        )}

        {mounted && (
          <section className="catalog-detail-section resource-binding-section">
            <h3>当前工作区挂载</h3>
            <ul className="resource-binding-list">
              {resource.bindings.map(binding => (
                <li key={binding.input} className="resource-binding-item">
                  <code>{binding.input}</code>
                  {!resource.inline && (
                    <Badge tone="muted">{versionPolicyLabel[binding.versionPolicy]}</Badge>
                  )}
                  <code title={binding.resolvedRevision}>
                    {bindingRevisionLabel(binding)}
                  </code>
                </li>
              ))}
            </ul>
            <p className="catalog-muted">
              资源按当前工作区独立保存；工作区内的应用和运行共用这里的选择。
            </p>
          </section>
        )}

        {(mounted || !resource.installed) && (
          <section className="catalog-detail-section">
            <h3>版本解析</h3>
            {(policies.length ? policies : [resource.defaultVersionPolicy]).map(policy => (
              <p key={policy} className="catalog-muted">{policyExplanation(resource, policy)}</p>
            ))}
          </section>
        )}

        <section className="catalog-detail-section">
          <h3>资源文件</h3>
          {resource.references.length ? (
            <ul className="catalog-file-list">
              {resource.references.map((reference) => (
                <li key={reference.path}>
                  <strong>{reference.title}</strong>
                  <code>{reference.path}</code>
                </li>
              ))}
            </ul>
          ) : (
            <p className="catalog-muted">目录未提供文件清单。</p>
          )}
        </section>
      </div>
    </Drawer>
  );
}

function UnmountDialog({
  resource,
  workspace,
  workspaceName,
  onClose,
  onRefresh,
}: {
  resource?: ResourceView;
  workspace: string;
  workspaceName: string;
  onClose: () => void;
  onRefresh: () => void;
}) {
  const [attempt, setAttempt] = useState(0);
  const [planState, setPlanState] = useState<{
    workspace: string;
    plan: CatalogPlan;
  }>();
  const [loading, setLoading] = useState(false);
  const [applying, setApplying] = useState(false);
  const [error, setError] = useState("");

  const resourceSourceId = resource?.entry.sourceId;
  const resourceId = resource?.id;
  const installedRevision = resource?.installed?.revision;
  const installedKey = resource?.bindings
    .map(binding =>
      `${binding.input}:${binding.versionPolicy}:${binding.entryRef.revision}:${binding.resolvedRevision ?? ""}`
    )
    .join("|");

  useEffect(() => {
    if (!resource) return;
    setPlanState(undefined);
    setError("");
    setApplying(false);
    if (!workspace) {
      setLoading(false);
      setError("先选择工作区");
      return;
    }
    let active = true;
    setLoading(true);
    planUnmountResource(workspace, resource)
      .then((plan) => {
        if (active) setPlanState({ workspace, plan });
      })
      .catch((reason) => {
        if (active) setError(messageOf(reason));
      })
      .finally(() => {
        if (active) setLoading(false);
      });
    return () => {
      active = false;
    };
  }, [resourceSourceId, resourceId, installedRevision, installedKey, workspace, attempt]);

  if (!resource) return null;
  const plan = planState?.plan;
  const blockers = resourcePlanBlockers(plan);
  const hasItems = Boolean(plan?.items.length);
  const workspaceMatches = Boolean(planState && planState.workspace === workspace);
  const canConfirm = Boolean(
    plan
    && hasItems
    && blockers.length === 0
    && workspace
    && workspaceMatches
    && !loading
    && !applying
    && !error,
  );
  const confirmReason = applying
    ? "正在处理，请稍候"
    : !workspace
      ? "先选择工作区"
      : planState && !workspaceMatches
        ? "当前工作区已变化，请重新生成计划"
        : !hasItems
          ? "计划中没有可应用的变更"
          : blockers.length > 0
            ? "存在阻断项，无法取消挂载"
            : error
              ? "计划已失效，请重新生成计划"
              : undefined;

  async function confirm() {
    if (!resource || !plan || !canConfirm) return;
    setApplying(true);
    setError("");
    try {
      await applyResourcePlan(workspace, plan);
    } catch (reason) {
      setError(messageOf(reason));
      setApplying(false);
      return;
    }
    setApplying(false);
    toast(`已从「${workspaceName}」取消挂载`, "ok");
    onRefresh();
    onClose();
  }

  const aliases = resourceAliases(resource);
  const mountedVersions = [...new Set(
    resource.bindings.map(binding => binding.resolvedRevision || bindingRevisionLabel(binding)),
  )];

  return (
    <Dialog
      open
      onClose={onClose}
      closeDisabledReason={applying ? "正在取消挂载" : undefined}
      title={`取消挂载 ${resource.name}`}
      footer={
        <>
          <Button
            variant="secondary"
            disabled={applying}
            onClick={onClose}
          >
            取消
          </Button>
          {!loading && error && (
            <Button
              variant="secondary"
              disabled={applying}
              onClick={() => setAttempt(value => value + 1)}
            >
              {plan ? "重新生成计划" : "重试"}
            </Button>
          )}
          {plan && !loading && (
            <Button
              variant="danger"
              disabled={!canConfirm}
              disabledReason={canConfirm ? undefined : confirmReason}
              onClick={() => void confirm()}
            >
              {applying ? "正在取消挂载…" : "确认取消挂载"}
            </Button>
          )}
        </>
      }
    >
      <div className="catalog-detail resource-mount">
        <p className="catalog-detail-description">
          {workspace ? `当前工作区「${workspaceName}」` : "尚未选择工作区"}
          {" · "}{resource.entry.sourceId}{" · "}
          {repositoryLabel(resource.source.repository)}
        </p>
        <dl className="catalog-meta">
          <dt>挂载别名</dt>
          <dd>
            {aliases.length ? aliases.map(alias => <code key={alias}>{alias}</code>) : "无"}
          </dd>
          {resource.installed && (
            <>
              <dt>已装修订</dt>
              <dd><code>{resource.installed.revision}</code></dd>
            </>
          )}
          <dt>已挂载版本</dt>
          <dd>
            {mountedVersions.length === 0 && "未挂载"}
            {mountedVersions.map(version => (
              <code key={version}>{version}</code>
            ))}
          </dd>
        </dl>
        <p className="catalog-muted">
          仅从当前工作区取消挂载，不会影响其他工作区、目录来源或已发布资源。
        </p>
        {loading ? (
          <>
            <p className="catalog-muted">
              正在由 Engine 生成 remove 计划并检查依赖与权限…
            </p>
            <Skeleton lines={4} />
          </>
        ) : (
          <>
            {error && (
              <div className="catalog-problem" role="alert">
                <CircleX size={15} strokeWidth={1.75} aria-hidden="true" />
                <span>{error}</span>
              </div>
            )}
            {plan && (
              <>
                {hasItems ? (
                  <ul className="catalog-file-list">
                    {plan.items.map((item, index) => (
                      <li
                        key={`${item.entry.sourceId}:${item.entry.entryId}:${index}`}
                      >
                        <div>
                          <strong>
                            {item.entry.displayName || item.entry.entryId}
                          </strong>
                          <div className="catalog-muted">
                            {item.entry.sourceId}/{item.entry.entryId}
                            {shortRevision(item.fromRevision || item.entry.revision)
                              ? ` · ${shortRevision(item.fromRevision || item.entry.revision)}`
                              : ""}
                          </div>
                        </div>
                        <Badge tone={item.action === "remove" ? "err" : "muted"}>
                          {planActionLabel[item.action]}
                        </Badge>
                      </li>
                    ))}
                  </ul>
                ) : (
                  <p className="catalog-muted">计划中没有需要变更的条目。</p>
                )}
                {blockers.length > 0 && (
                  <div className="catalog-problem" role="alert">
                    <TriangleAlert
                      size={15}
                      strokeWidth={1.75}
                      aria-hidden="true"
                    />
                    <span>
                      <strong>存在阻断项，无法取消挂载：</strong>
                      {blockers.join("；")}
                    </span>
                  </div>
                )}
                {blockers.length === 0 && hasItems && !error && (
                  <p className="catalog-muted">
                    确认后由 Engine 应用 remove 计划，仅更新当前工作区的资源选择。
                  </p>
                )}
              </>
            )}
          </>
        )}
      </div>
    </Dialog>
  );
}

export function Resources() {
  const { online, workspace, workspaceInfo, navigate, refreshWorkspaces } = useStudio();
  const workspaceRef = useRef(workspace);
  workspaceRef.current = workspace;
  const loadSeq = useRef(0);
  const [snapshot, setSnapshot] = useState<ResourceSnapshot>(() => emptySnapshot());
  const [query, setQuery] = useState("");
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [detailId, setDetailId] = useState("");
  const [mountId, setMountId] = useState("");
  const [unmountId, setUnmountId] = useState("");
  const [publishOpen, setPublishOpen] = useState(false);

  const load = useCallback(async () => {
    const targetWorkspace = workspaceRef.current;
    const seq = ++loadSeq.current;
    if (!targetWorkspace) {
      setLoading(false);
      setSnapshot(emptySnapshot());
      return;
    }
    setLoading(true);
    setError("");
    try {
      const [next] = await Promise.all([loadResources(targetWorkspace), refreshWorkspaces()]);
      if (seq !== loadSeq.current || workspaceRef.current !== targetWorkspace) {
        return;
      }
      setSnapshot(next);
    } catch (reason) {
      if (seq !== loadSeq.current || workspaceRef.current !== targetWorkspace) {
        return;
      }
      setError(messageOf(reason));
    } finally {
      if (
        seq === loadSeq.current
        && workspaceRef.current === targetWorkspace
      ) {
        setLoading(false);
      }
    }
  }, [refreshWorkspaces]);

  useEffect(() => {
    setPublishOpen(false);
  }, [workspace]);

  useEffect(() => {
    loadSeq.current++;
    setQuery("");
    setDetailId("");
    setMountId("");
    setUnmountId("");
    setError("");
    if (!online || !workspace) {
      setLoading(false);
      setSnapshot(emptySnapshot());
      return;
    }
    setSnapshot(emptySnapshot(workspace));
    setLoading(true);
    void load();
  }, [online, workspace, load]);

  const hasCurrentSnapshot = snapshot.workspaceId === workspace;
  const currentSnapshot = useMemo(() => hasCurrentSnapshot && (snapshot.generatedFrom || !loading)
    ? { ...snapshot, resources: resourceViews(snapshot, workspaceInfo) }
    : emptySnapshot(), [hasCurrentSnapshot, snapshot, workspaceInfo, loading]);
  const workspaceName = workspaceInfo?.name?.trim() || "当前工作区";
  const visible = useMemo(
    () => currentSnapshot.resources.filter(resource => matches(resource, query)),
    [currentSnapshot.resources, query],
  );
  const detail = currentSnapshot.resources.find(
    resource => resourceKey(resource) === detailId,
  );
  const mounting = currentSnapshot.resources.find(
    resource => resourceKey(resource) === mountId && resource.source.permission === "readable",
  );
  const unmounting = currentSnapshot.resources.find(
    resource => resourceKey(resource) === unmountId && resource.installed,
  );
  const updateCount = currentSnapshot.checks.filter(
    check => check.status === "update",
  ).length;
  const checkProblems = currentSnapshot.checks.filter(
    check => check.status === "unreadable" || check.status === "removed",
  );

  return (
    <>
      <div className="document-page-body catalog-page-body">
        {!online ? (
          <div className="catalog-empty">
            <EmptyState
              icon={<Boxes size={32} strokeWidth={1.75} />}
              title="引擎未连接"
              description="连接后浏览当前工作区的代码、协议、知识、Mock 与数据资源。"
            />
          </div>
        ) : !workspace ? (
          <div className="catalog-empty">
            <EmptyState
              icon={<Boxes size={32} strokeWidth={1.75} />}
              title="还没有工作区"
              description="创建或选择工作区后，即可管理它的插件、目录源与资源。"
              action={
                <Button
                  size="sm"
                  variant="primary"
                  onClick={() =>
                    navigate("settings", { settingsTab: "workspace" })
                  }
                >
                  管理应用与工作区
                </Button>
              }
            />
          </div>
        ) : (
          <>
            <div className="catalog-toolbar resource-toolbar">
              <div className="resource-toolbar-lead">
                <span className="catalog-toolbar-label">
                  资源目录
                  <span>{currentSnapshot.resources.length}</span>
                </span>
                <span
                  className="resource-workspace-chip"
                  title={`当前工作区：${workspaceName}`}
                >
                  当前工作区 · {workspaceName}
                </span>
              </div>
              <div className="catalog-toolbar-end">
                {updateCount > 0 && (
                  <Badge tone="warn" title="catalog.check 检测到可更新的资源">
                    {updateCount} 个可更新
                  </Badge>
                )}
                <div className="catalog-search">
                  <Input
                    value={query}
                    icon={<Search size={15} strokeWidth={1.75} />}
                    placeholder="搜索资源、类型或来源"
                    aria-label="搜索资源"
                    onChange={(event) => setQuery(event.target.value)}
                  />
                </div>
                <Button
                  variant="ghost"
                  size="sm"
                  icon={<RefreshCw size={15} strokeWidth={1.75} />}
                  disabled={!online || loading}
                  onClick={() => void load()}
                >
                  {loading ? "刷新中…" : "刷新"}
                </Button>
                <Button
                  variant="primary"
                  size="sm"
                  icon={<Plus size={15} strokeWidth={1.75} />}
                  onClick={() => setPublishOpen(true)}
                >
                  发布资源
                </Button>
              </div>
            </div>

            {error && (
              <div className="catalog-notice" role="alert">
                <CircleX size={15} strokeWidth={1.75} aria-hidden="true" />
                <span>{error}</span>
              </div>
            )}
            {checkProblems.length > 0 && (
              <div className="catalog-notice" role="alert">
                <CircleX size={15} strokeWidth={1.75} aria-hidden="true" />
                <span>
                  {checkProblems.length} 个资源检查异常：
                  {checkProblems
                    .map(check =>
                      `${check.entry.sourceId}/${check.entry.entryId} ${checkLabel(check.status)}：${check.reason}`,
                    )
                    .join("；")}
                </span>
              </div>
            )}
            {currentSnapshot.problems.length > 0 && (
              <div className="catalog-notice" role="alert">
                <CircleX size={15} strokeWidth={1.75} aria-hidden="true" />
                <span>
                  {currentSnapshot.problems.length} 个资源条目无法读取：
                  {currentSnapshot.problems
                    .slice(0, 3)
                    .map(problem =>
                      `${problem.sourceId}/${problem.path ?? ""} ${problem.problem}`,
                    )
                    .join("；")}
                  {currentSnapshot.problems.length > 3 ? "；更多见扩展 → 来源" : ""}
                </span>
              </div>
            )}

            <div className="catalog-scroll">
              <div className="catalog-stack">
                {(loading || (!error && !hasCurrentSnapshot))
                  && !currentSnapshot.resources.length ? (
                  <Skeleton lines={6} />
                ) : visible.length ? (
                  <div className="catalog-group">
                    <div className="catalog-group-label">
                      当前工作区的资源
                      <span>{visible.length}</span>
                    </div>
                    <div className="catalog-list">
                      {visible.map(resource => (
                        <ResourceRow
                          key={resourceKey(resource)}
                          resource={resource}
                          onDetail={() => setDetailId(resourceKey(resource))}
                          onMount={() => setMountId(resourceKey(resource))}
                          onUnmount={() => setUnmountId(resourceKey(resource))}
                        />
                      ))}
                    </div>
                  </div>
                ) : (
                  <div className="catalog-empty">
                    <EmptyState
                      icon={<Boxes size={32} strokeWidth={1.75} />}
                      title={query.trim() ? "没有匹配的资源" : "当前工作区还没有资源"}
                      description={
                        query.trim()
                          ? "换个关键词，或清空搜索。"
                          : "在扩展 → 来源配置当前工作区的资源仓，或发布一个新资源。"
                      }
                      action={
                        query.trim() ? (
                          <Button size="sm" onClick={() => setQuery("")}>
                            清空搜索
                          </Button>
                        ) : (
                          <div className="catalog-empty-actions">
                            <Button
                              size="sm"
                              variant="primary"
                              icon={<Plus size={15} strokeWidth={1.75} />}
                              onClick={() => setPublishOpen(true)}
                            >
                              发布资源
                            </Button>
                            <Button
                              size="sm"
                              variant="ghost"
                              onClick={() =>
                                navigate("extensions", { extensionTab: "sources" })
                              }
                            >
                              配置目录源
                            </Button>
                          </div>
                        )
                      }
                    />
                  </div>
                )}
              </div>
            </div>
          </>
        )}
      </div>

      <ResourceDetail
        key={detail ? `${workspace}:${resourceKey(detail)}` : "empty-resource-detail"}
        resource={detail}
        workspaceName={workspaceName}
        onClose={() => setDetailId("")}
        onMount={() => {
          if (detail) setMountId(resourceKey(detail));
        }}
        onUnmount={() => {
          if (detail) setUnmountId(resourceKey(detail));
        }}
      />
      <MountDialog
        key={mounting ? `${workspace}:${resourceKey(mounting)}` : "mount-closed"}
        resource={mounting}
        workspace={workspace}
        workspaceName={workspaceName}
        onClose={() => setMountId("")}
        onRefresh={() => void load()}
      />
      <UnmountDialog
        key={unmounting ? `${workspace}:${resourceKey(unmounting)}` : "unmount-closed"}
        resource={unmounting}
        workspace={workspace}
        workspaceName={workspaceName}
        onClose={() => setUnmountId("")}
        onRefresh={() => void load()}
      />
      {publishOpen && (
        <PublishWizard
          initialKind="resource"
          key={workspace}
          workspace={workspace}
          online={online}
          onClose={() => setPublishOpen(false)}
          onPublished={receipt => {
            setPublishOpen(false);
            const reference = receipt.mergeRequest ? "MR !" + receipt.mergeRequest : receipt.commit?.slice(0, 10);
            toast("发布已提交 · " + reference, "ok");
            void load();
          }}
        />
      )}
    </>
  );
}
