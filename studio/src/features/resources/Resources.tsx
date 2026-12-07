import { useEffect, useMemo, useState } from "react";
import {
  Boxes,
  ChevronRight,
  Eye,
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
  RESOURCE_DATA_MODE,
  bindingFor,
  loadResources,
  mountResource,
  type ResourceKind,
  type ResourceSnapshot,
  type ResourceVersionPolicy,
  type ResourceView,
} from "./api";
import "./resources.css";

function messageOf(reason: unknown) {
  return reason instanceof Error ? reason.message : String(reason);
}

function kindLabel(kind: ResourceKind) {
  if (kind === "code") return "代码";
  if (kind === "protocol") return "协议";
  if (kind === "knowledge") return "知识";
  if (kind === "mock") return "Mock";
  return "数据";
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

function ResourceCard({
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
  return (
    <article className={"resource-card" + (mounted ? " is-mounted" : "")}>
      <button type="button" className="resource-card-head" onClick={onDetail}>
        <span className="resource-card-icon" aria-hidden="true">
          <Icon size={17} strokeWidth={1.75} />
        </span>
        <span className="resource-card-copy">
          <strong>{resource.name}</strong>
          <span>{resource.description}</span>
        </span>
        <ChevronRight
          className="resource-card-chevron"
          size={15}
          strokeWidth={1.75}
          aria-hidden="true"
        />
      </button>
      <div className="resource-card-meta">
        <Badge tone="muted">{kindLabel(resource.kind)}</Badge>
        <Badge tone="info">
          {policyLabel(
            resource.binding?.versionPolicy ?? resource.defaultVersionPolicy,
          )}
        </Badge>
        <Badge tone={mounted ? "ok" : "muted"}>
          {mounted ? "已挂载" : "未挂载"}
        </Badge>
      </div>
      <div className="resource-card-source">
        {resource.source.repository}
        {resource.source.directory ? "/" + resource.source.directory : ""}
      </div>
      <footer className="resource-card-footer">
        <code className="resource-card-source">
          {(
            resource.binding?.resolvedRevision ||
            resource.resolvedRevision ||
            "待构建解析"
          ).slice(0, 12)}
        </code>
        <div className="resource-actions">
          <Button variant="ghost" size="sm" onClick={onDetail}>
            详情
          </Button>
          <Button variant="secondary" size="sm" onClick={onMount}>
            {mounted ? "调整版本" : "挂载"}
          </Button>
        </div>
      </footer>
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
    resource?.binding?.versionPolicy ??
      resource?.defaultVersionPolicy ??
      "fixed",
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
      toast(
        RESOURCE_DATA_MODE === "mock"
          ? "挂载流程已验证，当前为 mock 资源目录"
          : "资源已挂载",
        "ok",
      );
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
              busy ||
              !workspace ||
              (policy === "fixed" && !isFullCommit(fixedRevision.trim()))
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
        <div className="resource-detail">
          <p>
            {workspace || "尚未选择工作区"} · {resource.source.repository}
          </p>
          <div className="resource-policy-options">
            <label
              className={
                "resource-policy-option" +
                (policy === "fixed" ? " is-selected" : "")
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
                "resource-policy-option" +
                (policy === "track-branch" ? " is-selected" : "")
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
                <span>
                  使用来源声明的默认分支，并在每次检查时提示目录修订变化。
                </span>
              </span>
            </label>
            <label
              className={
                "resource-policy-option" +
                (policy === "follow-build" ? " is-selected" : "")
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
                <span>
                  从当前被测构建解析资源提交，适合代码与协议随构建联动。
                </span>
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
            <p className="resource-notice is-error" role="alert">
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
  const [referencesOpen, setReferencesOpen] = useState(true);
  if (!resource) return null;
  return (
    <Drawer
      open
      onClose={onClose}
      title={resource.name}
      width={580}
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>
            关闭
          </Button>
          <Button variant="primary" onClick={onMount}>
            {resource.binding ? "调整版本策略" : "挂载到工作区"}
          </Button>
        </>
      }
    >
      <div className="resource-detail">
        <p>{resource.description}</p>
        <dl className="resource-meta">
          <dt>类型</dt>
          <dd>{kindLabel(resource.kind)}</dd>
          <dt>来源仓</dt>
          <dd>
            <code>{resource.source.repository}</code>
          </dd>
          <dt>目录</dt>
          <dd>
            <code>{resource.source.directory || "仓库根目录"}</code>
          </dd>
          <dt>分支</dt>
          <dd>{resource.source.branch}</dd>
          <dt>当前解析修订</dt>
          <dd>
            <code>
              {resource.binding?.resolvedRevision ||
                resource.resolvedRevision ||
                "等待构建解析"}
            </code>
          </dd>
          <dt>版本策略</dt>
          <dd>
            {policyLabel(
              resource.binding?.versionPolicy ?? resource.defaultVersionPolicy,
            )}
          </dd>
          <dt>挂载状态</dt>
          <dd>
            <Badge tone={resource.binding ? "ok" : "muted"}>
              {resource.binding ? "已挂载" : "未挂载"}
            </Badge>
          </dd>
        </dl>
        <div className="resource-actions">
          <Button variant="secondary" onClick={onMount}>
            {resource.binding ? "调整版本策略" : "挂载到工作区"}
          </Button>
          <Button
            variant="ghost"
            icon={<Eye size={14} strokeWidth={1.75} />}
            onClick={() => setReferencesOpen((value) => !value)}
          >
            {referencesOpen
              ? "收起引用"
              : `查看引用 (${resource.references.length})`}
          </Button>
          <Button
            variant="ghost"
            icon={<ExternalLink size={14} strokeWidth={1.75} />}
            onClick={() =>
              window.open(
                sourceURL(resource.source.repository),
                "_blank",
                "noopener,noreferrer",
              )
            }
          >
            打开来源
          </Button>
        </div>
        {referencesOpen && (
          <section className="resource-section">
            <h3>引用它的 Case</h3>
            {resource.references.length ? (
              <ul className="resource-reference-list">
                {resource.references.map((reference) => (
                  <li key={reference.path}>
                    <strong>{reference.title}</strong>
                    <code>{reference.path}</code>
                  </li>
                ))}
              </ul>
            ) : (
              <p className="resource-notice">目前没有 Case 引用这个资源。</p>
            )}
          </section>
        )}
      </div>
    </Drawer>
  );
}

export function Resources() {
  const { online, workspace } = useStudio();
  const [snapshot, setSnapshot] = useState<ResourceSnapshot>({
    generatedFrom: "",
    resources: [],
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
    try {
      setSnapshot(await loadResources());
    } catch (reason) {
      setError(messageOf(reason));
    } finally {
      setLoading(false);
    }
  }

  useEffect(() => {
    if (!online) {
      setSnapshot({ generatedFrom: "", resources: [] });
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
    <div className="resource-center">
      <PageHeader
        title="资源库"
        description="浏览代码、协议、知识、Mock 与数据资源，并固定工作区使用的修订。"
        actions={
          <Button
            variant="primary"
            size="sm"
            icon={<Plus size={15} strokeWidth={1.75} />}
            onClick={() => setPublishOpen(true)}
          >
            发布资源
          </Button>
        }
      />

      {!online ? (
        <EmptyState
          icon={<Boxes size={32} strokeWidth={1.75} />}
          title="连接 Engine 后查看资源"
          description="资源挂载和工作区修订解析依赖 Engine。"
        />
      ) : (
        <>
          {error && (
            <p className="resource-notice is-error" role="alert">
              {error}
            </p>
          )}
          {RESOURCE_DATA_MODE === "mock" && (
            <p className="resource-notice" role="status">
              当前资源与引用 Case 使用集中 mock 数据；挂载入口会调用同一套
              catalog plan/apply 适配层。
            </p>
          )}
          <div className="resource-toolbar">
            <Input
              className="resource-toolbar-search"
              value={query}
              icon={<Search size={15} strokeWidth={1.75} />}
              placeholder="搜索资源、来源或引用 Case"
              onChange={(event) => setQuery(event.target.value)}
            />
            <Button
              variant="ghost"
              size="sm"
              icon={<RefreshCw size={15} strokeWidth={1.75} />}
              disabled={loading}
              onClick={() => void load()}
            >
              {loading ? "刷新中…" : "刷新"}
            </Button>
          </div>

          {loading && !snapshot.resources.length ? (
            <Skeleton lines={7} />
          ) : visible.length ? (
            <div className="resource-grid">
              {visible.map((resource) => (
                <ResourceCard
                  key={resource.id}
                  resource={resource}
                  onDetail={() => setDetailId(resource.id)}
                  onMount={() => setMountId(resource.id)}
                />
              ))}
            </div>
          ) : (
            <EmptyState
              icon={<Boxes size={32} strokeWidth={1.75} />}
              title="没有匹配的资源"
              description="搜索资源名称、来源仓或引用它的 Case。"
            />
          )}
        </>
      )}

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
