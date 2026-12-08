import { useEffect, useMemo, useState } from "react";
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
} from "lucide-react";
import { useStudio } from "../../StudioContext";
import type { ResourceBinding } from "../../generated/protocol";
import {
  Badge,
  Button,
  Dialog,
  Drawer,
  EmptyState,
  Field,
  Input,
  PageHeader,
  Skeleton,
  toast,
} from "../../ui";
import { PublishWizard } from "../publish/PublishWizard";
import {
  bindingFor,
  loadResources,
  mountResource,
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

function isFullCommit(value: string) {
  return /^[0-9a-f]{40}$/i.test(value);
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
    resource.description,
    kindLabel(resource.kind),
    policyLabel(resource.defaultVersionPolicy),
    resource.source.repository,
    resource.source.directory,
    ...resource.references.flatMap((reference) => [
      reference.title,
      reference.path,
    ]),
  ].some((value) => value.toLowerCase().includes(needle));
}

function shortRevision(value: string) {
  return value ? value.slice(0, 8) : "";
}

function ResourceRow({
  resource,
  onDetail,
  onMount,
}: {
  resource: ResourceView;
  onDetail: () => void;
  onMount: () => void;
}) {
  const Icon = resourceIcon(resource.kind);
  const mounted = Boolean(resource.binding);
  const policy = resource.binding?.versionPolicy ?? resource.defaultVersionPolicy;
  const revision = resource.binding?.resolvedRevision || resource.resolvedRevision;
  return (
    <article className={"catalog-row" + (mounted ? " is-mounted" : "")}>
      <span className="catalog-row-icon" aria-hidden="true">
        <Icon size={17} strokeWidth={1.75} />
      </span>
      <div className="catalog-row-main">
        <div className="catalog-row-title">
          <strong>{resource.name}</strong>
          <Badge tone="muted">{kindLabel(resource.kind)}</Badge>
          <Badge tone="info">{policyLabel(policy)}</Badge>
          <Badge tone={mounted ? "ok" : "muted"}>
            {mounted ? "已挂载" : "未挂载"}
          </Badge>
        </div>
        <p className="catalog-row-description">
          {resource.description || "来源未提供说明"}
        </p>
        <div className="catalog-row-meta">
          <span className="catalog-row-source">
            {resource.source.repository || "未声明来源"}
          </span>
          <span className="catalog-dot" aria-hidden="true" />
          <code>{shortRevision(revision) || "待解析"}</code>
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
        <Button variant="secondary" size="sm" onClick={onMount}>
          {mounted ? "调整版本" : "挂载"}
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
    resource?.binding?.versionPolicy
      ?? resource?.defaultVersionPolicy
      ?? "fixed",
  );
  const [fixedRevision, setFixedRevision] = useState(
    resource?.binding?.resolvedRevision || resource?.resolvedRevision || "",
  );
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    if (!resource) return;
    setPolicy(resource.binding?.versionPolicy ?? resource.defaultVersionPolicy);
    setFixedRevision(
      resource.binding?.resolvedRevision || resource.resolvedRevision || "",
    );
    setError("");
  }, [resource?.id]);

  async function submit() {
    if (!resource) return;
    setBusy(true);
    setError("");
    try {
      const binding = bindingFor(resource, policy, fixedRevision.trim());
      const mounted = await mountResource(workspace, resource, binding);
      onMounted(mounted);
      toast("资源已挂载", "ok");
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
      title={resource ? `挂载 ${resource.name}` : "挂载资源"}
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
              || (policy === "fixed" && !isFullCommit(fixedRevision.trim()))
            }
            disabledReason={
              !workspace
                ? "先选择工作区"
                : policy === "fixed" && !isFullCommit(fixedRevision.trim())
                  ? "填写完整 SHA"
                  : undefined
            }
            onClick={() => void submit()}
          >
            {busy ? "挂载中…" : "挂载到工作区"}
          </Button>
        </>
      }
    >
      {resource && (
        <div className="catalog-detail resource-mount">
          <p className="catalog-detail-description">
            {workspace || "尚未选择工作区"} · {resource.source.repository || "未声明来源"}
          </p>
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
                <span>始终读取填写的完整提交，适合复现实验和审计。</span>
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
                <span>使用来源声明的默认分支，并在每次检查时提示目录修订变化。</span>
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
                <span>从当前被测构建解析资源提交，适合代码与协议随构建联动。</span>
              </span>
            </label>
          </div>
          {policy === "fixed" && (
            <div className="resource-fixed-input">
              <Field
                label="完整提交"
                hint="必须填写完整 SHA；固定提交不会随来源变化。"
              >
                <Input
                  value={fixedRevision}
                  placeholder="40 位 Git commit"
                  onChange={(event) => setFixedRevision(event.target.value)}
                />
              </Field>
            </div>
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
}: {
  resource?: ResourceView;
  onClose: () => void;
  onMount: () => void;
}) {
  if (!resource) return null;
  const mounted = Boolean(resource.binding);
  const policy = resource.binding?.versionPolicy ?? resource.defaultVersionPolicy;
  const revision = resource.binding?.resolvedRevision || resource.resolvedRevision;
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
          <Button variant="primary" onClick={onMount}>
            {mounted ? "调整版本策略" : "挂载到工作区"}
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
          <dt>来源仓</dt>
          <dd><code>{repository || "未声明"}</code></dd>
          <dt>目录</dt>
          <dd><code>{resource.source.directory || "仓库根目录"}</code></dd>
          <dt>分支</dt>
          <dd>{resource.source.branch || "未声明"}</dd>
          <dt>当前修订</dt>
          <dd><code>{revision || "等待构建解析"}</code></dd>
          <dt>版本策略</dt>
          <dd><Badge tone="info">{policyLabel(policy)}</Badge></dd>
          <dt>挂载状态</dt>
          <dd>
            <Badge tone={mounted ? "ok" : "muted"}>
              {mounted ? "已挂载" : "未挂载"}
            </Badge>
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

export function Resources() {
  const { online, workspace, navigate } = useStudio();
  const [snapshot, setSnapshot] = useState<ResourceSnapshot>({
    generatedFrom: "",
    resources: [],
    problems: [],
  });
  const [query, setQuery] = useState("");
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [detailId, setDetailId] = useState("");
  const [mountId, setMountId] = useState("");
  const [publishOpen, setPublishOpen] = useState(false);

  async function load() {
    setLoading(true);
    setError("");
    setSnapshot(current => ({ ...current, problems: [] }));
    try {
      setSnapshot(await loadResources(workspace));
    } catch (reason) {
      setError(messageOf(reason));
    } finally {
      setLoading(false);
    }
  }

  useEffect(() => {
    if (!online) {
      setSnapshot({ generatedFrom: "", resources: [], problems: [] });
      return;
    }
    void load();
  }, [online, workspace]);

  const visible = useMemo(
    () => snapshot.resources.filter((resource) => matches(resource, query)),
    [snapshot.resources, query],
  );
  const detail = snapshot.resources.find(
    (resource) => resource.id === detailId,
  );
  const mounting = snapshot.resources.find(
    (resource) => resource.id === mountId,
  );

  function applyBinding(binding: ResourceBinding) {
    setSnapshot((current) => ({
      ...current,
      resources: current.resources.map((resource) =>
        resource.id === binding.entryRef.entryId
          ? {
              ...resource,
              binding,
              resolvedRevision:
                binding.resolvedRevision || resource.resolvedRevision,
            }
          : resource,
      ),
    }));
  }

  return (
    <div className="document-page resource-page">
      <PageHeader
        title="资源"
        actions={
          <>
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
          </>
        }
      />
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
                <div className="catalog-search">
                  <Input
                    value={query}
                    icon={<Search size={15} strokeWidth={1.75} />}
                    placeholder="搜索资源、类型或来源"
                    aria-label="搜索资源"
                    onChange={(event) => setQuery(event.target.value)}
                  />
                </div>
              </div>
            </div>

            {error && (
              <div className="catalog-notice" role="alert">
                <CircleX size={15} strokeWidth={1.75} aria-hidden="true" />
                <span>{error}</span>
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
                  {snapshot.problems.length > 3 ? "；更多见设置 → 目录源" : ""}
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
                          key={resource.id}
                          resource={resource}
                          onDetail={() => setDetailId(resource.id)}
                          onMount={() => setMountId(resource.id)}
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
                          : "在设置 → 目录源配置资源仓，或发布一个新资源。"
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
                                navigate("settings", { settingsTab: "catalog" })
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
        key={detail?.id ?? "empty-resource-detail"}
        resource={detail}
        onClose={() => setDetailId("")}
        onMount={() => {
          if (detail) setMountId(detail.id);
        }}
      />
      <MountDialog
        resource={mounting}
        workspace={workspace}
        onClose={() => setMountId("")}
        onMounted={applyBinding}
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
    </div>
  );
}
