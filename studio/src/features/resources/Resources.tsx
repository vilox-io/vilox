import { useEffect, useMemo, useRef, useState } from "react";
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
  CatalogPlanItem,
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
  Skeleton,
  toast,
} from "../../ui";
import { PublishWizard } from "../publish/PublishWizard";
import {
  applyResourcePlan,
  bindingFor,
  loadResources,
  mountResource,
  planUnmountResource,
  resourceAlias,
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

function kindLabel(kind: ResourceKind) {
  if (kind === "code") return "代码";
  if (kind === "protocol") return "协议";
  if (kind === "knowledge") return "知识";
  if (kind === "protobuf-descriptor-set") return "协议描述符";
  if (kind === "mock-rules") return "Mock 规则";
  if (kind === "dataset") return "数据集";
  return kind;
}

function policyLabel(policy: ResourceVersionPolicy) {
  if (policy === "fixed") return "固定提交";
  if (policy === "track-branch") return "跟踪分支";
  return "跟随构建";
}

function resourcePolicyLabel(resource: ResourceView, policy: ResourceVersionPolicy) {
  return resource.inline ? "固定内容" : policyLabel(policy);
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

function planActionLabel(action: CatalogPlanItem["action"]) {
  if (action === "remove") return "移除";
  if (action === "upgrade") return "更新";
  if (action === "mount") return "挂载";
  if (action === "install") return "安装";
  if (action === "publish") return "发布";
  if (action === "keep") return "保持";
  return "复用";
}

function sourceURL(repository: string) {
  const scp = /^git@([^:]+):(.+)$/.exec(repository);
  if (scp) return "https://" + scp[1] + "/" + scp[2].replace(/\.git$/, "");
  if (/^https?:\/\//.test(repository)) return repository.replace(/\.git$/, "");
  return repository;
}

function resourceIcon(kind: ResourceKind) {
  if (kind === "protocol") return Link2;
  if (kind === "code") return FileCode2;
  if (kind === "dataset") return Database;
  return Boxes;
}

function matches(resource: ResourceView, query: string) {
  const needle = query.trim().toLowerCase();
  if (!needle) return true;
  return [
    resource.id,
    resource.name,
    resourceAlias(resource),
    resource.description,
    kindLabel(resource.kind),
    resourcePolicyLabel(resource, resource.defaultVersionPolicy),
    resource.entry.sourceId,
    resource.source.repository,
    resource.source.directory,
    ...resource.references.flatMap((reference) => [
      reference.title,
      reference.path,
    ]),
  ].some((value) => value.toLowerCase().includes(needle));
}

function resourceKey(resource: ResourceView) {
  return `${resource.entry.sourceId}/${resource.id}`;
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
  const mounted = Boolean(resource.binding);
  const policy = resource.binding?.versionPolicy ?? resource.defaultVersionPolicy;
  const alias = resourceAlias(resource);
  const mountedRevision = resource.binding?.resolvedRevision || "";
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
          <Badge tone="info">{resourcePolicyLabel(resource, policy)}</Badge>
          <Badge tone={mounted ? "ok" : "muted"}>
            {mounted ? "已挂载" : "未挂载"}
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
            title={`${resource.entry.sourceId} · ${resource.source.repository || "未声明来源"}`}
          >
            {resource.entry.sourceId} · {resource.source.repository || "未声明来源"}
          </span>
          <span className="catalog-dot" aria-hidden="true" />
          <span>别名 <code>{alias}</code></span>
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
                <code title={mountedRevision}>
                  {shortRevision(mountedRevision)
                    || (policy === "follow-build" ? "待构建解析" : "待解析")}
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
        {mounted && (
          <Button variant="ghost" size="sm" onClick={onUnmount}>
            取消挂载
          </Button>
        )}
        <Button variant="secondary" size="sm" onClick={onMount}>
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
  onClose,
  onMounted,
}: {
  resource?: ResourceView;
  workspace: string;
  onClose: () => void;
  onMounted: (binding: ResourceBinding) => void;
}) {
  const [policy, setPolicy] = useState<ResourceVersionPolicy>(
    resource?.inline
      ? "fixed"
      : resource?.binding?.versionPolicy
        ?? resource?.defaultVersionPolicy
        ?? "fixed",
  );
  const [fixedRevision, setFixedRevision] = useState(
    resource?.binding?.resolvedRevision || "",
  );
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    if (!resource) return;
    setPolicy(
      resource.inline
        ? "fixed"
        : resource.binding?.versionPolicy ?? resource.defaultVersionPolicy,
    );
    setFixedRevision(
      resource.binding?.resolvedRevision || "",
    );
    setError("");
  }, [resource?.entry.sourceId, resource?.id]);

  const requiresCommit = Boolean(
    resource && !resource.inline && policy === "fixed",
  );
  const updating = resource?.check?.status === "update";

  async function submit() {
    if (!resource) return;
    setBusy(true);
    setError("");
    try {
      const binding = bindingFor(resource, policy, fixedRevision.trim());
      const mounted = await mountResource(workspace, resource, binding);
      onMounted(mounted);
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
      title={
        resource
          ? `${updating ? "更新" : "挂载"} ${resource.name}`
          : "挂载资源"
      }
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>
            取消
          </Button>
          <Button
            variant="primary"
            disabled={
              busy
              || !workspace
              || (requiresCommit && !isFullCommit(fixedRevision.trim()))
            }
            disabledReason={
              !workspace
                ? "先选择工作区"
                : requiresCommit && !isFullCommit(fixedRevision.trim())
                  ? "填写 40 或 64 位完整 SHA"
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
            {workspace || "尚未选择工作区"} · {resource.entry.sourceId} · {resource.source.repository || "未声明来源"}
          </p>
          {resource.inline ? (
            <p className="catalog-muted">
              {policyExplanation(resource, "fixed")}无需填写 Git 提交。
            </p>
          ) : (
            <>
              <div className="resource-policy-options">
                <label
                  className={
                    "resource-policy-option"
                    + (policy === "fixed" ? " is-selected" : "")
                  }
                >
                  <input
                    type="radio"
                    name="version-policy"
                    value="fixed"
                    checked={policy === "fixed"}
                    onChange={() => setPolicy("fixed")}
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
                    name="version-policy"
                    value="track-branch"
                    checked={policy === "track-branch"}
                    onChange={() => setPolicy("track-branch")}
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
                    name="version-policy"
                    value="follow-build"
                    checked={policy === "follow-build"}
                    onChange={() => setPolicy("follow-build")}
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
                      onChange={(event) => setFixedRevision(event.target.value)}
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
  onClose,
  onMount,
  onUnmount,
}: {
  resource?: ResourceView;
  onClose: () => void;
  onMount: () => void;
  onUnmount: () => void;
}) {
  if (!resource) return null;
  const mounted = Boolean(resource.binding);
  const policy = resource.binding?.versionPolicy ?? resource.defaultVersionPolicy;
  const alias = resourceAlias(resource);
  const mountedRevision = resource.binding?.resolvedRevision || "";
  const hasUpdate = resource.check?.status === "update";
  const repository = resource.source.repository;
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
          {mounted && (
            <Button variant="ghost" onClick={onUnmount}>
              取消挂载
            </Button>
          )}
          <Button variant="primary" onClick={onMount}>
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
          <dt>挂载别名</dt>
          <dd>
            <code>{alias}</code>
            <span className="catalog-muted">
              {mounted ? "保留已有挂载别名" : "新建挂载默认使用资源 ID"}
            </span>
          </dd>
          <dt>来源 ID</dt>
          <dd><code>{resource.entry.sourceId}</code></dd>
          <dt>来源仓</dt>
          <dd><code>{repository || "未声明"}</code></dd>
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
          <dt>已挂载版本</dt>
          <dd>
            <code>
              {mountedRevision
                || (mounted
                  ? (policy === "follow-build" ? "运行准备时解析" : "待解析")
                  : "未挂载")}
            </code>
          </dd>
          <dt>版本策略</dt>
          <dd><Badge tone="info">{resourcePolicyLabel(resource, policy)}</Badge></dd>
          <dt>挂载状态</dt>
          <dd>
            <Badge tone={mounted ? "ok" : "muted"}>
              {mounted ? "已挂载" : "未挂载"}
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

        {repository && (
          <div className="catalog-detail-actions">
            <Button
              variant="ghost"
              icon={<ExternalLink size={14} strokeWidth={1.75} />}
              onClick={() =>
                window.open(
                  sourceURL(repository),
                  "_blank",
                  "noopener,noreferrer",
                )
              }
            >
              打开来源
            </Button>
          </div>
        )}

        <section className="catalog-detail-section">
          <h3>版本解析</h3>
          <p className="catalog-muted">{policyExplanation(resource, policy)}</p>
        </section>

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
  onClose,
  onUnmounted,
}: {
  resource?: ResourceView;
  workspace: string;
  onClose: () => void;
  onUnmounted: (resource: ResourceView) => void;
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
  const installedRevision = resource?.binding?.entryRef.revision;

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
  }, [resourceSourceId, resourceId, installedRevision, workspace, attempt]);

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
        ? "工作区已切换，请重新生成计划"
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
    toast("已从当前工作区取消挂载", "ok");
    onUnmounted(resource);
    onClose();
  }

  return (
    <Dialog
      open
      onClose={() => {
        if (!applying) onClose();
      }}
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
          {workspace || "尚未选择工作区"} · {resource.entry.sourceId} · {resource.source.repository || "未声明来源"}
        </p>
        <dl className="catalog-meta">
          <dt>挂载别名</dt>
          <dd><code>{resourceAlias(resource)}</code></dd>
          <dt>已挂载版本</dt>
          <dd><code>{resource.binding?.resolvedRevision || "待解析"}</code></dd>
        </dl>
        <p className="catalog-muted">
          仅从当前工作区取消挂载，不会删除目录来源或已发布资源。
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
                          {planActionLabel(item.action)}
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
                    确认后由 Engine 应用 remove 计划，仅更新当前工作区。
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
  const { online, workspace, navigate } = useStudio();
  const workspaceRef = useRef(workspace);
  workspaceRef.current = workspace;
  const loadSeq = useRef(0);
  const [snapshot, setSnapshot] = useState<ResourceSnapshot>({
    generatedFrom: "",
    resources: [],
    problems: [],
    checks: [],
  });
  const [query, setQuery] = useState("");
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [detailId, setDetailId] = useState("");
  const [mountId, setMountId] = useState("");
  const [unmountId, setUnmountId] = useState("");
  const [publishOpen, setPublishOpen] = useState(false);

  async function load() {
    const targetWorkspace = workspaceRef.current;
    const seq = ++loadSeq.current;
    setLoading(true);
    setError("");
    setSnapshot(current => ({ ...current, problems: [] }));
    try {
      const next = await loadResources(targetWorkspace);
      if (
        seq !== loadSeq.current
        || workspaceRef.current !== targetWorkspace
      ) {
        return;
      }
      setSnapshot(next);
    } catch (reason) {
      if (
        seq !== loadSeq.current
        || workspaceRef.current !== targetWorkspace
      ) {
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
  }

  useEffect(() => {
    if (!online) {
      loadSeq.current++;
      setLoading(false);
      setSnapshot({
        generatedFrom: "",
        resources: [],
        problems: [],
        checks: [],
      });
      return;
    }
    void load();
  }, [online, workspace]);

  const visible = useMemo(
    () => snapshot.resources.filter((resource) => matches(resource, query)),
    [snapshot.resources, query],
  );
  const detail = snapshot.resources.find(
    (resource) => resourceKey(resource) === detailId,
  );
  const mounting = snapshot.resources.find(
    (resource) => resourceKey(resource) === mountId,
  );
  const unmounting = snapshot.resources.find(
    (resource) => resourceKey(resource) === unmountId,
  );
  const updateCount = snapshot.checks.filter(
    (check) => check.status === "update",
  ).length;
  const checkProblems = snapshot.checks.filter(
    (check) => check.status === "unreadable" || check.status === "removed",
  );

  function applyBinding(binding: ResourceBinding) {
    setSnapshot((current) => ({
      ...current,
      resources: current.resources.map((resource) =>
        resource.entry.sourceId === binding.entryRef.sourceId && resource.id === binding.entryRef.entryId
          ? {
              ...resource,
              binding,
              resolvedRevision:
                binding.resolvedRevision || "",
              check: undefined,
            }
          : resource,
      ),
      checks: current.checks.filter(
        (check) =>
          check.entry.sourceId !== binding.entryRef.sourceId
          || check.entry.entryId !== binding.entryRef.entryId,
      ),
    }));
    void load();
  }

  function applyUnmount(resource: ResourceView) {
    setSnapshot((current) => ({
      ...current,
      resources: current.resources.map((candidate) =>
        candidate.entry.sourceId === resource.entry.sourceId
          && candidate.id === resource.id
          ? {
              ...candidate,
              binding: undefined,
              resolvedRevision: "",
              check: undefined,
            }
          : candidate,
      ),
      checks: current.checks.filter(
        (check) =>
          check.entry.sourceId !== resource.entry.sourceId
          || check.entry.entryId !== resource.id,
      ),
    }));
    void load();
  }

  return (
    <>
      <div className="document-page-body catalog-page-body">
        {!online ? (
          <div className="catalog-empty">
            <EmptyState
              icon={<Boxes size={32} strokeWidth={1.75} />}
              title="引擎未连接"
              description="连接后浏览代码、协议、知识、Mock 与数据资源。"
            />
          </div>
        ) : (
          <>
            <div className="catalog-toolbar">
              <span className="catalog-toolbar-label">
                资源目录
                <span>{snapshot.resources.length}</span>
              </span>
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
            {snapshot.problems.length > 0 && (
              <div className="catalog-notice" role="alert">
                <CircleX size={15} strokeWidth={1.75} aria-hidden="true" />
                <span>
                  {snapshot.problems.length} 个资源条目无法读取：
                  {snapshot.problems
                    .slice(0, 3)
                    .map(problem =>
                      `${problem.sourceId}/${problem.path ?? ""} ${problem.problem}`,
                    )
                    .join("；")}
                  {snapshot.problems.length > 3 ? "；更多见扩展 → 来源" : ""}
                </span>
              </div>
            )}

            <div className="catalog-scroll">
              <div className="catalog-stack">
                {loading && !snapshot.resources.length ? (
                  <Skeleton lines={6} />
                ) : visible.length ? (
                  <div className="catalog-group">
                    <div className="catalog-group-label">
                      全部资源
                      <span>{visible.length}</span>
                    </div>
                    <div className="catalog-list">
                      {visible.map((resource) => (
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
                      title={query ? "没有匹配的资源" : "还没有资源"}
                      description={
                        query
                          ? "换个关键词，或清空搜索。"
                          : "在扩展 → 来源配置资源仓，或发布一个新资源。"
                      }
                      action={
                        query ? (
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
        key={detail ? resourceKey(detail) : "empty-resource-detail"}
        resource={detail}
        onClose={() => setDetailId("")}
        onMount={() => {
          if (detail) setMountId(resourceKey(detail));
        }}
        onUnmount={() => {
          if (detail) setUnmountId(resourceKey(detail));
        }}
      />
      <MountDialog
        resource={mounting}
        workspace={workspace}
        onClose={() => setMountId("")}
        onMounted={applyBinding}
      />
      <UnmountDialog
        resource={unmounting}
        workspace={workspace}
        onClose={() => setUnmountId("")}
        onUnmounted={applyUnmount}
      />
      <PublishWizard
        open={publishOpen}
        workspace={workspace}
        online={online}
        onClose={() => setPublishOpen(false)}
        onPublished={() => {
          setPublishOpen(false);
          toast("发布已提交", "ok");
        }}
      />
    </>
  );
}
