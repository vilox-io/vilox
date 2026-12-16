import { useEffect, useMemo, useState } from "react";
import {
  ArrowUpCircle,
  Boxes,
  CheckCircle2,
  ChevronRight,
  Download,
  FileCode2,
  Layers3,
  Link2,
  RefreshCw,
  Search,
  ShieldAlert,
  Trash2,
} from "lucide-react";
import { platformLabel } from "../../device-display";
import { useStudio } from "../../StudioContext";
import type {
  CatalogEntryRef,
  CatalogPlan,
  CatalogPlanItem,
  ResourceBinding,
} from "../../generated/protocol";
import { Badge, Button, Drawer, EmptyState, Input, Select, Skeleton, toast } from "../../ui";
import {
  applyMarketPlan,
  checkCasePackages,
  entryDetail,
  entryKey,
  getCaseSource,
  getWorkspaceCaseState,
  listMarketEntries,
  planInstall,
  planRemove,
  planUpgrade,
  sourceLabel,
  type MarketCheckResult,
  type MarketEntryDetail,
  type MarketRequirement,
  type WorkspaceCaseSelectionEntry,
  type WorkspaceCaseState,
} from "./market-data";
import "./market.css";

type CasePlanAction = "install" | "upgrade" | "remove";
type CaseDrawerMode = CasePlanAction | "installed";

interface CaseRow {
  key: string;
  detail: MarketEntryDetail;
  installed?: WorkspaceCaseSelectionEntry;
  check?: MarketCheckResult;
  catalogAvailable: boolean;
}

interface CaseAppOption {
  id: string;
  name: string;
  label: string;
}

type WorkspaceApplicationsView = {
  workspaceId: string;
  name: string;
  apps?: Record<string, string>;
  appId?: string;
  applications?: Array<{ id: string; name: string; targets?: Record<string, string> }>;
};

const ALL_APPS = "__all_apps__";
const ALL_PLATFORMS = "__all_platforms__";

const planActionLabel: Record<CatalogPlanItem["action"], string> = {
  install: "安装",
  mount: "挂载",
  upgrade: "更新",
  remove: "移除",
  publish: "发布",
  keep: "保留",
  reuse: "复用",
};

const checkStatusLabel: Record<MarketCheckResult["status"], string> = {
  current: "已是最新",
  update: "可更新",
  unreadable: "来源不可读",
  removed: "来源已移除",
};

const versionPolicyLabel: Record<ResourceBinding["versionPolicy"], string> = {
  fixed: "固定提交",
  "track-branch": "跟踪分支",
  "follow-build": "跟随构建",
};

function messageOf(cause: unknown, fallback: string) {
  return cause instanceof Error && cause.message ? cause.message : fallback;
}

function shortRevision(revision?: string) {
  return revision ? revision.replace(/^sha256:/, "").slice(0, 10) : "";
}

function dependencyLabel(entry: CatalogEntryRef) {
  return entry.displayName ?? entry.entryId;
}

function formatTime() {
  return new Date().toLocaleTimeString("zh-CN", {
    hour: "2-digit",
    minute: "2-digit",
    hour12: false,
  });
}

function caseDefaultMode(row: CaseRow): CaseDrawerMode {
  if (!row.installed) return "install";
  const blocked = row.check?.status === "removed" || row.check?.status === "unreadable";
  if (
    row.catalogAvailable
    && !blocked
    && row.installed.entry.revision
    && row.detail.entry.revision !== row.installed.entry.revision
  ) {
    return "upgrade";
  }
  return "installed";
}

function planBlockers(plan?: CatalogPlan) {
  return plan?.items.reduce(
    (total, item) => total + item.conflicts.length + item.missingPermissions.length,
    0,
  ) ?? 0;
}

function bindingMatchesRequirement(binding: ResourceBinding, requirement: MarketRequirement) {
  if (requirement.kind !== "resource" || binding.entryRef.kind !== "resource") return false;
  const alias = requirement.as || requirement.entryId;
  return binding.input === alias
    && binding.entryRef.sourceId === requirement.sourceId
    && binding.entryRef.entryId === requirement.entryId;
}

function fallbackDetail(workspace: string, installed: WorkspaceCaseSelectionEntry): MarketEntryDetail {
  const cached = entryDetail(installed.entry, workspace);
  const requirements = cached.requirements.length
    ? cached.requirements
    : installed.dependencies.map(entry => ({
        entry,
        kind: entry.kind,
        sourceId: entry.sourceId,
        entryId: entry.entryId,
        versionConstraint: entry.version,
        revision: entry.revision || undefined,
        actions: [],
        optional: false,
        permissions: [],
      }));
  return {
    ...cached,
    entry: installed.entry,
    description: cached.metadataAvailable
      ? cached.description
      : "该用例包已安装，但当前目录源未提供详情。",
    packageDirectory: cached.packageDirectory || installed.entry.entryId,
    dependencies: installed.dependencies.length ? installed.dependencies : cached.dependencies,
    requirements,
  };
}

function buildCaseRows(
  workspace: string,
  entries: MarketEntryDetail[],
  installedCases: WorkspaceCaseSelectionEntry[],
  checks: MarketCheckResult[],
): CaseRow[] {
  const checksByKey = new Map(checks.map(check => [entryKey(check.entry), check]));
  const installedByKey = new Map(installedCases.map(item => [entryKey(item.entry), item]));
  const known = new Set<string>();
  const rows = entries.map(detail => {
    const key = entryKey(detail.entry);
    known.add(key);
    return {
      key,
      detail,
      installed: installedByKey.get(key),
      check: checksByKey.get(key),
      catalogAvailable: true,
    };
  });
  const installedOnly = installedCases
    .filter(item => !known.has(entryKey(item.entry)))
    .sort((left, right) =>
      dependencyLabel(left.entry).localeCompare(dependencyLabel(right.entry))
    )
    .map(installed => {
      const key = entryKey(installed.entry);
      return {
        key,
        detail: fallbackDetail(workspace, installed),
        installed,
        check: checksByKey.get(key),
        catalogAvailable: false,
      };
    });
  return [...rows, ...installedOnly];
}

function rowAppIds(row: CaseRow) {
  return [...new Set(
    (row.detail.apps ?? []).map(app => app.trim()).filter(Boolean)
  )];
}

function rowAppIdsLabel(row: CaseRow, apps: CaseAppOption[]) {
  const ids = rowAppIds(row);
  if (!ids.length) return "应用未声明";
  return ids.map(id => apps.find(app => app.id === id)?.label || id).join(" · ");
}

function rowMatches(row: CaseRow, search: string, workspace: string, apps: CaseAppOption[]) {
  if (!search) return true;
  const haystack = [
    row.detail.entry.displayName,
    row.detail.entry.entryId,
    row.detail.entry.version,
    row.detail.author,
    row.detail.description,
    ...row.detail.apps,
    ...row.detail.platforms,
    ...row.detail.platforms.map(platformLabel),
    rowAppIdsLabel(row, apps),
    row.detail.businessDirectory,
    row.detail.packageDirectory,
    sourceLabel(row.detail.entry.sourceId, workspace),
    ...row.detail.dependencies.flatMap(entry => [entry.displayName, entry.entryId]),
  ]
    .filter(Boolean)
    .join(" ")
    .toLowerCase();
  return haystack.includes(search.toLowerCase());
}

function matchesPlatform(row: CaseRow, filter: string) {
  if (filter === ALL_PLATFORMS) return true;
  const platforms = (row.detail.platforms ?? []).map(platform => platform.trim()).filter(Boolean);
  return !platforms.length || platforms.includes(filter);
}

function matchesApp(row: CaseRow, filter: string) {
  if (filter === ALL_APPS) return true;
  return rowAppIds(row).includes(filter);
}

function workspaceAppOptions(
  workspaceInfo: WorkspaceApplicationsView | undefined,
  rows: CaseRow[],
): CaseAppOption[] {
  const apps = new Map<string, { id: string; name: string }>();
  if (workspaceInfo) {
    const defaultId = workspaceInfo.appId?.trim() || "";
    for (const app of workspaceInfo.applications ?? []) {
      const id = app?.id?.trim();
      if (!id) continue;
      apps.set(id, { id, name: app?.name?.trim() || id });
    }
    if (defaultId) {
      const current = apps.get(defaultId);
      apps.set(defaultId, {
        id: defaultId,
        name: current?.name || workspaceInfo.name?.trim() || defaultId,
      });
    }
  }
  const configuredTargets = new Set(Object.values(workspaceInfo?.apps ?? {}).map(value => value.trim()));
  for (const row of rows) {
    const ids = rowAppIds(row);
    const catalogAppName = ids.length === 1 ? row.detail.appName?.trim() || "" : "";
    for (const id of ids) {
      if (apps.has(id)) continue;
      const matchesLegacyDefault = workspaceInfo
        && !workspaceInfo.appId?.trim()
        && !(workspaceInfo.applications ?? []).length
        && configuredTargets.has(id);
      apps.set(id, {
        id,
        name: matchesLegacyDefault
          ? workspaceInfo.name?.trim() || catalogAppName || id
          : catalogAppName || id,
      });
    }
  }
  const items = [...apps.values()].sort((left, right) =>
    left.name.localeCompare(right.name, "zh-CN") || left.id.localeCompare(right.id)
  );
  const counts = new Map<string, number>();
  for (const item of items) counts.set(item.name, (counts.get(item.name) ?? 0) + 1);
  return items.map(item => ({
    ...item,
    label: (counts.get(item.name) ?? 0) > 1 && item.id
      ? `${item.name} · ${item.id}`
      : item.name,
  }));
}

function rowsByApplication(rows: CaseRow[], apps: CaseAppOption[]) {
  const byApp = new Map<string, Map<string, CaseRow[]>>();
  for (const row of rows) {
    const ids = rowAppIds(row);
    const appKey = ids[0] || "";
    const directory = row.detail.businessDirectory?.trim() || "";
    const directories = byApp.get(appKey) ?? new Map<string, CaseRow[]>();
    directories.set(directory, [...(directories.get(directory) ?? []), row]);
    byApp.set(appKey, directories);
  }
  return [...byApp.entries()]
    .map(([appKey, directories]) => ({
      appKey,
      appLabel: apps.find(app => app.id === appKey)?.label || appKey || "应用未声明",
      directories: [...directories.entries()]
        .sort(([left], [right]) => left.localeCompare(right, "zh-CN"))
        .map(([directory, items]) => ({
          directory,
          rows: [...items].sort((left, right) =>
            dependencyLabel(left.detail.entry).localeCompare(
              dependencyLabel(right.detail.entry),
              "zh-CN",
            )
          ),
        })),
    }))
    .sort((left, right) => left.appLabel.localeCompare(right.appLabel, "zh-CN"));
}

function planActionTone(action: CatalogPlanItem["action"]) {
  if (action === "remove") return "err" as const;
  if (action === "keep" || action === "reuse") return "muted" as const;
  return "info" as const;
}

function BindingList({ bindings }: { bindings: ResourceBinding[] }) {
  return (
    <ul className="market-binding-list">
      {bindings.map((binding, index) => (
        <li key={binding.input + ":" + entryKey(binding.entryRef) + ":" + index}>
          <span className="market-dependency-icon is-resource" aria-hidden="true">
            <Link2 size={15} strokeWidth={1.75} />
          </span>
          <span>
            <strong><code>{binding.input}</code> → {dependencyLabel(binding.entryRef)}</strong>
            <small>
              {binding.entryRef.kind} · {binding.entryRef.entryId}
              {binding.resolvedRevision
                ? ` · 锁定修订 ${shortRevision(binding.resolvedRevision)}`
                : " · 应用时解析修订"}
            </small>
          </span>
          <Badge tone="muted">{versionPolicyLabel[binding.versionPolicy]}</Badge>
        </li>
      ))}
    </ul>
  );
}

function RequirementList({
  requirements,
  plan,
  planning,
  installed,
  workspaceBindings,
}: {
  requirements: MarketRequirement[];
  plan?: CatalogPlan;
  planning: boolean;
  installed?: WorkspaceCaseSelectionEntry;
  workspaceBindings: ResourceBinding[];
}) {
  return (
    <ul className="market-dependency-list">
      {requirements.map((requirement, index) => {
        const resolved = plan?.items.find(item =>
          entryKey(item.entry) === entryKey(requirement.entry)
        );
        const currentBinding = installed && requirement.kind === "resource"
          ? workspaceBindings.find(binding => bindingMatchesRequirement(binding, requirement))
          : undefined;
        const details = [
          requirement.kind,
          requirement.versionConstraint
            ? `约束 ${requirement.versionConstraint}`
            : requirement.entry.version
              || (requirement.revision ? `修订 ${shortRevision(requirement.revision)}` : "未指定版本"),
          requirement.as ? `别名 ${requirement.as}` : "",
          requirement.policy ? `策略 ${versionPolicyLabel[requirement.policy]}` : "",
          requirement.actions.length ? `动作 ${requirement.actions.join("、")}` : "",
          requirement.optional ? "可选" : "",
          requirement.permissions.length ? `权限 ${requirement.permissions.join("、")}` : "",
        ].filter(Boolean).join(" · ");
        return (
          <li key={entryKey(requirement.entry) + ":" + index}>
            <span className={"market-dependency-icon is-" + requirement.kind} aria-hidden="true">
              {requirement.kind === "resource"
                ? <Layers3 size={15} strokeWidth={1.75} />
                : <Boxes size={15} strokeWidth={1.75} />}
            </span>
            <span>
              <strong>{dependencyLabel(requirement.entry)}</strong>
              <small>{details}</small>
              {installed && requirement.kind === "resource" && (
                <small>
                  {currentBinding
                    ? `当前绑定 ${currentBinding.input} · ${versionPolicyLabel[currentBinding.versionPolicy]}`
                    : "当前未找到匹配的资源绑定"}
                </small>
              )}
            </span>
            {planning ? (
              <Badge tone="muted">生成中</Badge>
            ) : resolved ? (
              <Badge tone={planActionTone(resolved.action)}>{planActionLabel[resolved.action]}</Badge>
            ) : null}
          </li>
        );
      })}
    </ul>
  );
}

function CaseDetailDrawer({
  row,
  workspace,
  apps,
  workspaceBindings,
  onClose,
  onChanged,
}: {
  row: CaseRow;
  workspace: string;
  apps: CaseAppOption[];
  workspaceBindings: ResourceBinding[];
  onClose: () => void;
  onChanged: (action: CasePlanAction, packageId: string) => void;
}) {
  const defaultMode = caseDefaultMode(row);
  const [removing, setRemoving] = useState(false);
  const [plan, setPlan] = useState<CatalogPlan>();
  const [planning, setPlanning] = useState(defaultMode !== "installed");
  const [applying, setApplying] = useState(false);
  const [error, setError] = useState("");
  const [planNonce, setPlanNonce] = useState(0);
  const mode: CaseDrawerMode = removing && row.installed ? "remove" : defaultMode;
  const requirements = row.detail.requirements;
  const relatedBindings = row.installed
    ? workspaceBindings.filter(binding => {
        const keys = new Set([
          ...row.installed!.dependencies.map(entryKey),
          ...row.detail.dependencies.map(entryKey),
        ]);
        return keys.has(entryKey(binding.entryRef));
      })
    : [];
  const blockers = planBlockers(plan);
  const hasPlan = Boolean(plan?.items.length);
  const busy = planning || applying;

  useEffect(() => {
    setPlan(undefined);
    setError("");
    if (mode === "installed") {
      setPlanning(false);
      return;
    }
    if ((mode === "remove" || mode === "upgrade") && !row.installed) {
      setPlanning(false);
      return;
    }
    if (mode === "install" && !row.catalogAvailable) {
      setPlanning(false);
      return;
    }
    let active = true;
    setPlanning(true);
    const request = mode === "remove"
      ? planRemove(workspace, row.installed!.entry)
      : mode === "upgrade"
        ? planUpgrade(workspace, row.detail.entry, true)
        : planInstall(workspace, row.detail.entry);
    void request
      .then(value => { if (active) setPlan(value); })
      .catch(cause => {
        if (active) {
          const fallback = mode === "remove"
            ? "生成移除计划失败"
            : mode === "upgrade"
              ? "生成更新计划失败"
              : "生成安装计划失败";
          setError(messageOf(cause, fallback));
        }
      })
      .finally(() => { if (active) setPlanning(false); });
    return () => { active = false; };
  }, [
    mode,
    planNonce,
    row.catalogAvailable,
    row.detail.entry.revision,
    row.installed?.entry.revision,
    row.key,
    workspace,
  ]);

  function close() {
    if (!applying) onClose();
  }

  async function applyPlan() {
    if (!plan || !hasPlan || blockers > 0 || busy || mode === "installed") return;
    setApplying(true);
    setError("");
    try {
      await applyMarketPlan(workspace, plan);
      toast(
        mode === "install"
          ? "用例已安装到应用"
          : mode === "upgrade"
            ? "用例包已更新"
            : "用例包已移除",
        "ok",
      );
      onChanged(mode, row.detail.entry.entryId);
    } catch (cause) {
      const fallback = mode === "remove" ? "移除失败" : mode === "upgrade" ? "更新失败" : "安装失败";
      setError(messageOf(cause, fallback));
    } finally {
      setApplying(false);
    }
  }

  const actionLabel = mode === "install" ? "安装" : mode === "upgrade" ? "更新" : "移除";
  const actionBusyLabel = applying
    ? mode === "remove"
      ? "移除中…"
      : mode === "upgrade"
        ? "更新中…"
        : "安装中…"
    : planning
      ? "生成计划中…"
      : mode === "remove"
        ? "确认移除"
        : mode === "upgrade"
          ? "更新到最新修订"
          : "安装到应用";
  const disabledReason = blockers
    ? "计划存在阻断项"
    : !hasPlan && !planning
      ? "计划中没有可应用的变更"
      : undefined;

  return (
    <Drawer
      open
      onClose={close}
      title={row.detail.entry.displayName ?? row.detail.entry.entryId}
      width={620}
      footer={
        <>
          <Button variant="ghost" disabled={applying} onClick={close}>关闭</Button>
          {row.installed && !removing && (
            <Button
              variant="secondary"
              icon={<Trash2 size={15} strokeWidth={1.75} />}
              disabled={applying}
              onClick={() => setRemoving(true)}
            >
              移除用例包
            </Button>
          )}
          {removing ? (
            <>
              <Button variant="ghost" disabled={applying} onClick={() => setRemoving(false)}>取消</Button>
              <Button
                variant="danger"
                icon={<Trash2 size={15} strokeWidth={1.75} />}
                disabled={busy || !hasPlan || blockers > 0}
                disabledReason={disabledReason}
                onClick={() => void applyPlan()}
              >
                {actionBusyLabel}
              </Button>
            </>
          ) : mode === "install" || mode === "upgrade" ? (
            <Button
              variant="primary"
              icon={mode === "upgrade"
                ? <ArrowUpCircle size={15} strokeWidth={1.75} />
                : <Download size={15} strokeWidth={1.75} />}
              disabled={busy || !hasPlan || blockers > 0}
              disabledReason={disabledReason}
              onClick={() => void applyPlan()}
            >
              {actionBusyLabel}
            </Button>
          ) : null}
        </>
      }
    >
      <div className="market-case-detail">
        <section className="market-case-detail-head">
          <span className="market-case-icon" aria-hidden="true">
            <FileCode2 size={20} strokeWidth={1.65} />
          </span>
          <div>
            <p>{row.detail.description}</p>
            <div className="market-inline-badges">
              {row.installed && <Badge tone="ok">已安装</Badge>}
              {row.check?.status === "update" && <Badge tone="warn">可更新</Badge>}
              {row.check?.status === "removed" && <Badge tone="err">来源已移除</Badge>}
              {row.check?.status === "unreadable" && <Badge tone="err">来源不可读</Badge>}
              {row.detail.platforms.map(platform => (
                <Badge tone="muted" key={platform}>{platformLabel(platform)}</Badge>
              ))}
              {rowAppIds(row).map(app => (
                <Badge tone="info" key={app}>
                  {apps.find(item => item.id === app)?.label || app}
                </Badge>
              ))}
              {!row.detail.platforms.length && <span className="market-muted">通用平台</span>}
              {!row.detail.apps.length && <span className="market-muted">适用 App 未声明</span>}
            </div>
          </div>
        </section>

        <dl className="market-definition-list market-case-facts">
          <div><dt>应用</dt><dd>{rowAppIdsLabel(row, apps)}</dd></div>
          {row.detail.author && <div><dt>作者</dt><dd>{row.detail.author}</dd></div>}
          {row.detail.entry.version && <div><dt>版本</dt><dd>{row.detail.entry.version}</dd></div>}
          <div><dt>来源</dt><dd>{sourceLabel(row.detail.entry.sourceId, workspace)}</dd></div>
          {(row.detail.packageDirectory || row.detail.entry.entryId) && (
            <div>
              <dt>目录</dt>
              <dd><code>{row.detail.packageDirectory || row.detail.entry.entryId}</code></dd>
            </div>
          )}
          <div><dt>修订</dt><dd><code>{shortRevision(row.detail.entry.revision) || "未声明"}</code></dd></div>
          {row.installed && row.check && (
            <div>
              <dt>检查</dt>
              <dd>{checkStatusLabel[row.check.status]} · {row.check.reason}</dd>
            </div>
          )}
        </dl>

        {row.installed && !row.catalogAvailable && row.check?.status !== "removed"
          && row.check?.status !== "unreadable" && (
          <p className="market-muted">当前目录源未提供该已安装用例包的详情，仍可检查或移除。</p>
        )}

        <section>
          <h3>适用环境</h3>
          {!row.detail.environments.length && <p className="market-muted">目录尚未提供适用环境。</p>}
          <ul className="market-chip-list">
            {row.detail.environments.map(environment => <li key={environment}>{environment}</li>)}
          </ul>
        </section>

        <section>
          <h3>文件清单</h3>
          {!row.detail.files.length && <p className="market-muted">目录尚未提供文件清单。</p>}
          <ul className="market-file-list">
            {row.detail.files.map(path => (
              <li key={path}>
                <FileCode2 size={14} strokeWidth={1.75} />
                <code>{path}</code>
              </li>
            ))}
          </ul>
        </section>

        <section>
          <h3>依赖与声明</h3>
          {!requirements.length && (
            <p className="market-muted">
              {row.detail.metadataAvailable ? "没有额外插件或资源依赖。" : "目录尚未提供依赖声明。"}
            </p>
          )}
          <RequirementList
            requirements={requirements}
            plan={plan}
            planning={planning}
            installed={row.installed}
            workspaceBindings={workspaceBindings}
          />
        </section>

        {row.installed && (relatedBindings.length > 0
          || requirements.some(requirement => requirement.kind === "resource")) && (
          <section>
            <h3>资源绑定</h3>
            {relatedBindings.length ? (
              <BindingList bindings={relatedBindings} />
            ) : (
              <p className="market-muted">未找到与当前用例包依赖匹配的资源绑定。</p>
            )}
          </section>
        )}

        {mode === "installed" ? (
          <section>
            <h3>安装状态</h3>
            <p className="market-muted">
              {row.check?.status === "current"
                ? "已安装修订与来源目录一致。"
                : row.check?.status === "update"
                  ? "发现可用更新，但当前目录暂未提供该用例包；来源恢复后可更新。"
                  : row.check?.status === "removed"
                    ? "来源已移除该用例包，已安装文件仍保留。"
                    : row.check?.status === "unreadable"
                      ? "来源当前不可读，已安装文件仍保留。"
                      : "当前目录源未提供该已安装用例包的详情。"}
            </p>
          </section>
        ) : (
          <section>
            <h3>{actionLabel}计划</h3>
            {mode === "remove" && (
              <div className="market-preserve-note">
                <ShieldAlert size={16} strokeWidth={1.75} aria-hidden="true" />
                <p>
                  移除只删除安装后未修改且未被其他用例包或应用内用例引用的文件；
                  本地修改和共享文件保留，关联插件与资源绑定不会自动删除。
                </p>
              </div>
            )}
            {planning && <Skeleton lines={4} />}
            {!planning && plan && (
              <>
                <div className="market-plan-counts">
                  <Badge tone="info">{plan.items.length} 个动作</Badge>
                  <Badge tone={blockers ? "err" : "ok"}>
                    {blockers ? `${blockers} 个阻断项` : `可${actionLabel}`}
                  </Badge>
                  {plan.bindings.length > 0 && (
                    <Badge tone="muted">{plan.bindings.length} 个资源绑定</Badge>
                  )}
                </div>
                {!plan.items.length && <p className="market-muted">计划中没有可应用的变更。</p>}
                <ul className="market-plan-items">
                  {plan.items.map((item, index) => {
                    const to = shortRevision(item.toRevision || item.entry.revision);
                    const revision = item.fromRevision && item.toRevision
                      && item.fromRevision !== item.toRevision
                      ? `${shortRevision(item.fromRevision)} → ${to}`
                      : to || "未声明修订";
                    return (
                      <li key={entryKey(item.entry) + ":" + item.action + ":" + index}>
                        <span className={"market-plan-state is-" + item.action} aria-hidden="true">
                          {item.action === "remove"
                            ? <Trash2 size={14} strokeWidth={1.75} />
                            : item.action === "install"
                              ? <Download size={14} strokeWidth={1.75} />
                              : item.action === "upgrade"
                                ? <ArrowUpCircle size={14} strokeWidth={1.75} />
                                : <CheckCircle2 size={14} strokeWidth={1.75} />}
                        </span>
                        <span>
                          <strong>{dependencyLabel(item.entry)}</strong>
                          <small>
                            {planActionLabel[item.action]} · {item.entry.kind} · {revision}
                            {item.entry.version ? ` · 版本 ${item.entry.version}` : ""}
                          </small>
                        </span>
                        <Badge tone={planActionTone(item.action)}>
                          {planActionLabel[item.action]}
                        </Badge>
                      </li>
                    );
                  })}
                </ul>
                <h4>资源绑定</h4>
                {plan.bindings.length ? (
                  <BindingList bindings={plan.bindings} />
                ) : (
                  <p className="market-muted">
                    {mode === "remove"
                      ? "移除用例包不会自动删除现有资源绑定。"
                      : "本次计划没有资源绑定变更。"}
                  </p>
                )}
                {plan.items.flatMap((item, itemIndex) =>
                  item.conflicts.map((conflict, conflictIndex) => (
                    <p
                      className="market-error-text"
                      key={`${itemIndex}-conflict-${conflictIndex}-${conflict.code}`}
                    >
                      <ShieldAlert size={14} strokeWidth={1.75} /> {conflict.message}
                    </p>
                  ))
                )}
                {plan.items.flatMap((item, itemIndex) =>
                  item.missingPermissions.map((permission, permissionIndex) => (
                    <p
                      className="market-error-text"
                      key={`${itemIndex}-permission-${permissionIndex}`}
                    >
                      <ShieldAlert size={14} strokeWidth={1.75} /> 缺少权限 {permission}
                    </p>
                  ))
                )}
                {mode !== "remove" && (
                  <p className="market-muted">
                    应用时会重新校验目标应用和目录源；本地文件与安装内容冲突时不会覆盖。
                  </p>
                )}
              </>
            )}
          </section>
        )}

        {error && (
          <div className="market-plan-error">
            <p className="market-error-text" role="alert">
              <ShieldAlert size={14} strokeWidth={1.75} /> {error}
            </p>
            {mode !== "installed" && !busy && (
              <Button
                size="sm"
                variant="ghost"
                icon={<RefreshCw size={14} strokeWidth={1.75} />}
                onClick={() => setPlanNonce(value => value + 1)}
              >
                重新生成计划
              </Button>
            )}
          </div>
        )}
      </div>
    </Drawer>
  );
}

export function CaseCenter({
  workspace,
  online,
  onConfigure,
  onInstalled,
}: {
  workspace: string;
  online: boolean;
  onConfigure: () => void;
  onInstalled: (packageId: string) => void;
}) {
  const studio = useStudio();
  const workspaceInfo = studio.workspaceInfo as WorkspaceApplicationsView | undefined;
  type CaseSourceState = Awaited<ReturnType<typeof getCaseSource>>;
  const emptySource = (): CaseSourceState => ({
    hasSources: false,
    sources: [],
    allSources: [],
    defaultSourceId: "",
    defaultSource: undefined,
  });
  const [source, setSource] = useState<CaseSourceState>();
  const [entries, setEntries] = useState<MarketEntryDetail[]>([]);
  const [workspaceState, setWorkspaceState] = useState<WorkspaceCaseState>({
    cases: [],
    bindings: [],
  });
  const [checks, setChecks] = useState<MarketCheckResult[]>([]);
  const [checkedAt, setCheckedAt] = useState("");
  const [query, setQuery] = useState("");
  const [appFilter, setAppFilter] = useState(ALL_APPS);
  const [platformFilter, setPlatformFilter] = useState(ALL_PLATFORMS);
  const [reloadKey, setReloadKey] = useState(0);
  const [loading, setLoading] = useState(true);
  const [loaded, setLoaded] = useState(false);
  const [error, setError] = useState("");
  const [selectedKey, setSelectedKey] = useState("");
  const search = query.trim();
  const rows = useMemo(
    () => buildCaseRows(workspace, entries, workspaceState.cases, checks),
    [checks, entries, workspace, workspaceState.cases],
  );
  const apps = useMemo(
    () => workspaceAppOptions(workspaceInfo, rows),
    [rows, workspaceInfo],
  );
  const appScopedRows = useMemo(
    () => rows.filter(row => matchesApp(row, appFilter)),
    [appFilter, rows],
  );
  const platformScopedRows = useMemo(
    () => appScopedRows.filter(row => matchesPlatform(row, platformFilter)),
    [appScopedRows, platformFilter],
  );
  const visibleRows = useMemo(
    () => platformScopedRows.filter(row => rowMatches(row, search, workspace, apps)),
    [apps, platformScopedRows, search, workspace],
  );
  const groupedRows = useMemo(() => rowsByApplication(visibleRows, apps), [apps, visibleRows]);
  const platformOptions = useMemo(() => {
    const values = new Set<string>(["android", "ios", "harmony"]);
    for (const row of rows) {
      for (const platform of row.detail.platforms ?? []) {
        const value = platform.trim();
        if (value) values.add(value);
      }
    }
    return [...values];
  }, [rows]);
  const selectedRow = visibleRows.find(row => row.key === selectedKey);
  const installedCount = visibleRows.filter(row => row.installed).length;
  const updateCount = visibleRows.filter(row => row.installed && row.check?.status === "update").length;
  const attentionCount = visibleRows.filter(row =>
    row.installed && (row.check?.status === "removed" || row.check?.status === "unreadable")
  ).length;
  const filterActive = appFilter !== ALL_APPS || platformFilter !== ALL_PLATFORMS || Boolean(search);
  const clearFilters = () => {
    setQuery("");
    setAppFilter(ALL_APPS);
    setPlatformFilter(ALL_PLATFORMS);
  };

  useEffect(() => {
    setSource(undefined);
    setEntries([]);
    setWorkspaceState({ cases: [], bindings: [] });
    setChecks([]);
    setCheckedAt("");
    setSelectedKey("");
    setQuery("");
    setAppFilter(ALL_APPS);
    setPlatformFilter(ALL_PLATFORMS);
    setError("");
    setLoaded(false);
  }, [workspace]);

  useEffect(() => {
    if (loading) return;
    if (appFilter !== ALL_APPS && !apps.some(app => app.id === appFilter)) {
      setAppFilter(ALL_APPS);
    }
    if (platformFilter !== ALL_PLATFORMS && !platformOptions.includes(platformFilter)) {
      setPlatformFilter(ALL_PLATFORMS);
    }
  }, [appFilter, apps, loading, platformFilter, platformOptions]);

  useEffect(() => {
    if (selectedKey && !visibleRows.some(row => row.key === selectedKey)) {
      setSelectedKey("");
    }
  }, [selectedKey, visibleRows]);

  useEffect(() => {
    if (!online || !workspace) {
      setLoading(false);
      setLoaded(false);
      return;
    }
    let active = true;
    setLoading(true);
    setError("");
    void (async () => {
      let checkError = "";
      let nextChecks: MarketCheckResult[] | undefined;
      try {
        nextChecks = await checkCasePackages(workspace);
      } catch (cause) {
        checkError = messageOf(cause, "检查用例包失败");
      }
      if (!active) return;
      if (nextChecks) {
        setChecks(nextChecks);
        setCheckedAt(formatTime());
      }
      const [sourceResult, entriesResult, stateResult] = await Promise.allSettled([
        getCaseSource(workspace),
        listMarketEntries("case", "", workspace),
        getWorkspaceCaseState(workspace),
      ]);
      if (!active) return;
      const failures: string[] = [];
      if (sourceResult.status === "fulfilled") {
        setSource(sourceResult.value);
      } else {
        setSource(emptySource());
        failures.push(messageOf(sourceResult.reason, "读取目录源失败"));
      }
      if (entriesResult.status === "fulfilled") {
        setEntries(entriesResult.value);
      } else {
        setEntries([]);
        failures.push(messageOf(entriesResult.reason, "读取用例目录失败"));
      }
      if (stateResult.status === "fulfilled") {
        setWorkspaceState(stateResult.value);
      } else {
        failures.push(messageOf(stateResult.reason, "读取已安装用例包失败"));
      }
      setError([checkError, ...failures].filter(Boolean).join("；"));
      setLoaded(true);
      setLoading(false);
    })();
    return () => { active = false; };
  }, [online, reloadKey, workspace]);

  if (!online) return <EmptyState title="引擎未连接" description="连接后可浏览用例目录。" />;
  if (!workspace) return <EmptyState title="还没有工作区" description="先选择或新建一个工作区，再浏览其中的用例包。" />;

  const configure = <Button size="sm" onClick={onConfigure}>配置目录源</Button>;
  if (!source) {
    if (loaded && error) {
      return (
        <EmptyState
          title="读取用例源失败"
          description={<span role="alert">{error}</span>}
          action={configure}
        />
      );
    }
    return <Skeleton lines={8} />;
  }
  if (!source.hasSources && !rows.length && !loading) {
    if (error) {
      return (
        <EmptyState
          icon={<ShieldAlert size={32} strokeWidth={1.75} />}
          title="读取用例目录失败"
          description={<span role="alert">{error}</span>}
          action={configure}
        />
      );
    }
    return (
      <EmptyState
        icon={<FileCode2 size={32} strokeWidth={1.75} />}
        title="还没有用例目录源"
        description="在「扩展 → 来源」中添加或接入目录源，即可浏览和安装用例包。"
        action={configure}
      />
    );
  }
  const unavailableSources = source.allSources.filter(item => item.error);

  return (
    <section className="market-section">
      {!source.hasSources && (
        <div className="market-case-notice" role="status">
          <div className="market-case-notice-copy">
            <ShieldAlert size={17} strokeWidth={1.75} />
            <p>当前没有可用用例目录源，仅显示已安装的用例包。</p>
          </div>
          {configure}
        </div>
      )}
      {unavailableSources.length > 0 && (
        <div className="market-case-notice" role="status">
          <div className="market-case-notice-copy">
            <ShieldAlert size={17} strokeWidth={1.75} />
            <p>
              部分目录源暂不可达：{unavailableSources.map(item => item.name || item.sourceId).join("、")}。
              其他来源和已安装用例包仍可使用。
            </p>
          </div>
          {configure}
        </div>
      )}
      <div className="market-case-filters">
        <Select
          aria-label="按应用筛选用例包"
          value={appFilter}
          onChange={event => setAppFilter(event.target.value)}
        >
          <option value={ALL_APPS}>全部应用</option>
          {apps.map(app => (
            <option key={app.id} value={app.id}>{app.label}</option>
          ))}
        </Select>
        <Select
          aria-label="按平台筛选用例包"
          value={platformFilter}
          onChange={event => setPlatformFilter(event.target.value)}
        >
          <option value={ALL_PLATFORMS}>全部平台</option>
          {platformOptions.map(platform => (
            <option key={platform} value={platform}>{platformLabel(platform)}</option>
          ))}
        </Select>
        <Input
          aria-label="搜索用例包"
          icon={<Search size={15} strokeWidth={1.75} />}
          placeholder="搜索用例包、来源、应用或目录"
          value={query}
          onChange={event => setQuery(event.target.value)}
        />
        <div className="market-case-filters-actions">
          <span className="market-toolbar-count">
            {filterActive ? `${visibleRows.length} / ${rows.length} 个用例包` : `${rows.length} 个用例包`}
          </span>
          <Button
            size="sm"
            variant="secondary"
            icon={<RefreshCw size={15} strokeWidth={1.75} />}
            disabled={loading}
            onClick={() => setReloadKey(value => value + 1)}
          >
            {loading ? "检查中…" : "检查更新"}
          </Button>
        </div>
      </div>
      {(checkedAt || installedCount > 0) && (
        <div className="market-case-statusbar">
          {checkedAt && <span className="market-checked-at">最近检查 {checkedAt}</span>}
          {installedCount > 0 && <Badge tone="muted">{installedCount} 个已安装</Badge>}
          {updateCount > 0 && <Badge tone="warn">{updateCount} 个可更新</Badge>}
          {attentionCount > 0 && <Badge tone="err">{attentionCount} 个来源异常</Badge>}
        </div>
      )}
      {error && <p className="market-error-text" role="alert">{error}</p>}
      {loading && !rows.length && <Skeleton lines={8} />}
      {!loading && !visibleRows.length && (
        <EmptyState
          icon={<FileCode2 size={32} strokeWidth={1.75} />}
          title={rows.length ? "当前筛选没有用例包" : "当前目录源暂无用例"}
          description={rows.length
            ? "调整应用、平台筛选或清空搜索。"
            : "刷新目录源，或在「扩展 → 来源」添加可用仓库。"}
          action={rows.length
            ? <Button size="sm" onClick={clearFilters}>清除筛选</Button>
            : configure}
        />
      )}
      {groupedRows.map(group => (
        <section className="market-case-group" key={group.appKey || "unknown-app"}>
          {appFilter === ALL_APPS && apps.length > 1 && (
            <div className="market-case-group-head">
              <strong>{group.appLabel}</strong>
              <Badge tone="muted">
                {group.directories.reduce((sum, directory) => sum + directory.rows.length, 0)} 个用例包
              </Badge>
            </div>
          )}
          {group.directories.map(directory => (
            <div className="market-case-directory" key={directory.directory || "all"}>
              {directory.directory && <h3>{directory.directory}</h3>}
              <div className="market-list">
                {directory.rows.map(row => (
                  <article className="market-row market-case-row" key={row.key}>
                    <button type="button" className="market-row-head" onClick={() => setSelectedKey(row.key)}>
                      <span className="market-row-icon" aria-hidden="true">
                        <FileCode2 size={17} strokeWidth={1.75} />
                      </span>
                      <span className="market-row-copy">
                        <span className="market-row-title">
                          <strong>{row.detail.entry.displayName ?? row.detail.entry.entryId}</strong>
                          {row.detail.entry.version && <Badge tone="muted">{row.detail.entry.version}</Badge>}
                          {row.installed && <Badge tone="ok">已安装</Badge>}
                          {row.check?.status === "update" && (
                            <Badge tone="warn" title={row.check.reason}>可更新</Badge>
                          )}
                          {row.check?.status === "removed" && (
                            <Badge tone="err" title={row.check.reason}>来源已移除</Badge>
                          )}
                          {row.check?.status === "unreadable" && (
                            <Badge tone="err" title={row.check.reason}>来源不可读</Badge>
                          )}
                        </span>
                        <span className="market-row-description">{row.detail.description}</span>
                      </span>
                      <ChevronRight className="market-row-chevron" size={15} strokeWidth={1.75} aria-hidden="true" />
                    </button>
                    <div className="market-row-meta">
                      {row.detail.author && <span>{row.detail.author}</span>}
                      <span><strong>应用</strong> {rowAppIdsLabel(row, apps)}</span>
                      <span><strong>来源</strong> {sourceLabel(row.detail.entry.sourceId, workspace)}</span>
                      <span>{row.detail.platforms.map(platformLabel).join(" · ") || "通用平台"}</span>
                      {(row.detail.packageDirectory || row.detail.entry.entryId) && (
                        <span>
                          <strong>目录</strong>{" "}
                          <code>{row.detail.packageDirectory || row.detail.entry.entryId}</code>
                        </span>
                      )}
                      <span>{row.detail.dependencies.length} 个依赖 · {row.detail.files.length} 个文件</span>
                    </div>
                  </article>
                ))}
              </div>
            </div>
          ))}
        </section>
      ))}
      {selectedRow && (
        <CaseDetailDrawer
          key={selectedRow.key}
          row={selectedRow}
          workspace={workspace}
          apps={apps}
          workspaceBindings={workspaceState.bindings}
          onClose={() => setSelectedKey("")}
          onChanged={(action, packageId) => {
            setSelectedKey("");
            setReloadKey(value => value + 1);
            if (action === "install") onInstalled(packageId);
          }}
        />
      )}
    </section>
  );
}
