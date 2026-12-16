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
import type {
  CatalogEntryRef,
  CatalogPlan,
  CatalogPlanItem,
  ResourceBinding,
} from "../../generated/protocol";
import { Badge, Button, Drawer, EmptyState, Input, Skeleton, toast } from "../../ui";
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

function fallbackDetail(installed: WorkspaceCaseSelectionEntry): MarketEntryDetail {
  const cached = entryDetail(installed.entry);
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
      : "该用例包已安装，但当前用例源未提供目录详情。",
    dependencies: installed.dependencies.length ? installed.dependencies : cached.dependencies,
    requirements,
  };
}

function buildCaseRows(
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
        detail: fallbackDetail(installed),
        installed,
        check: checksByKey.get(key),
        catalogAvailable: false,
      };
    });
  return [...rows, ...installedOnly];
}

function rowMatches(row: CaseRow, search: string) {
  if (!search) return true;
  const haystack = [
    row.detail.entry.displayName,
    row.detail.entry.entryId,
    row.detail.entry.version,
    row.detail.author,
    row.detail.description,
    ...row.detail.apps,
    ...row.detail.platforms,
    ...row.detail.dependencies.flatMap(entry => [entry.displayName, entry.entryId]),
  ]
    .filter(Boolean)
    .join(" ")
    .toLowerCase();
  return haystack.includes(search.toLowerCase());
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
  workspaceBindings,
  onClose,
  onChanged,
}: {
  row: CaseRow;
  workspace: string;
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
        ? planUpgrade(workspace, row.installed!.entry)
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
          ? "用例已安装到工作区"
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
          : "安装到工作区";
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
              {row.detail.apps.map(app => <Badge tone="info" key={app}>{app}</Badge>)}
              {!row.detail.platforms.length && <span className="market-muted">平台未声明</span>}
              {!row.detail.apps.length && <span className="market-muted">适用 App 未声明</span>}
            </div>
          </div>
        </section>

        <dl className="market-definition-list market-case-facts">
          {row.detail.author && <div><dt>作者</dt><dd>{row.detail.author}</dd></div>}
          {row.detail.entry.version && <div><dt>版本</dt><dd>{row.detail.entry.version}</dd></div>}
          <div><dt>来源</dt><dd>{sourceLabel(row.detail.entry.sourceId)}</dd></div>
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
          <p className="market-muted">当前用例源未提供该已安装用例包的目录详情，仍可检查或移除。</p>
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
            <h3>当前工作区绑定</h3>
            {relatedBindings.length ? (
              <BindingList bindings={relatedBindings} />
            ) : (
              <p className="market-muted">未找到与当前用例包依赖匹配的资源绑定。</p>
            )}
          </section>
        )}

        {mode === "installed" ? (
          <section>
            <h3>工作区状态</h3>
            <p className="market-muted">
              {row.check?.status === "current"
                ? "已安装修订与来源目录一致。"
                : row.check?.status === "update"
                  ? "发现可用更新，但当前用例源不包含该用例包；切回原用例源后可更新。"
                  : row.check?.status === "removed"
                    ? "来源已移除该用例包，已安装文件仍在工作区。"
                    : row.check?.status === "unreadable"
                      ? "来源当前不可读，已安装文件仍在工作区。"
                      : "当前用例源未提供该已安装用例包的目录详情。"}
            </p>
          </section>
        ) : (
          <section>
            <h3>{actionLabel}计划</h3>
            {mode === "remove" && (
              <div className="market-preserve-note">
                <ShieldAlert size={16} strokeWidth={1.75} aria-hidden="true" />
                <p>
                  移除只删除安装后未修改且未被其他用例包或工作区用例引用的文件；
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
                    应用时会重新校验工作区和目录源；本地文件与安装内容冲突时不会覆盖。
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
  const [source, setSource] = useState<Awaited<ReturnType<typeof getCaseSource>>>();
  const [entries, setEntries] = useState<MarketEntryDetail[]>([]);
  const [workspaceState, setWorkspaceState] = useState<WorkspaceCaseState>({
    cases: [],
    bindings: [],
  });
  const [checks, setChecks] = useState<MarketCheckResult[]>([]);
  const [checkedAt, setCheckedAt] = useState("");
  const [query, setQuery] = useState("");
  const [reloadKey, setReloadKey] = useState(0);
  const [loading, setLoading] = useState(true);
  const [loaded, setLoaded] = useState(false);
  const [error, setError] = useState("");
  const [selectedKey, setSelectedKey] = useState("");
  const search = query.trim();
  const rows = useMemo(
    () => buildCaseRows(entries, workspaceState.cases, checks),
    [checks, entries, workspaceState.cases],
  );
  const visibleRows = useMemo(
    () => rows.filter(row => rowMatches(row, search)),
    [rows, search],
  );
  const selectedRow = rows.find(row => row.key === selectedKey);
  const installedCount = rows.filter(row => row.installed).length;
  const updateCount = rows.filter(row => row.installed && row.check?.status === "update").length;
  const attentionCount = rows.filter(row =>
    row.installed && (row.check?.status === "removed" || row.check?.status === "unreadable")
  ).length;

  useEffect(() => {
    setSource(undefined);
    setEntries([]);
    setWorkspaceState({ cases: [], bindings: [] });
    setChecks([]);
    setCheckedAt("");
    setSelectedKey("");
    setError("");
    setLoaded(false);
  }, [workspace]);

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
      try {
        const [nextSource, nextEntries, nextState] = await Promise.all([
          getCaseSource(workspace),
          listMarketEntries("case", "", workspace),
          getWorkspaceCaseState(workspace),
        ]);
        if (!active) return;
        setSource(nextSource);
        setEntries(nextEntries);
        setWorkspaceState(nextState);
        setError(checkError);
      } catch (cause) {
        if (active) setError(checkError || messageOf(cause, "读取用例中心失败"));
      } finally {
        if (active) {
          setLoaded(true);
          setLoading(false);
        }
      }
    })();
    return () => { active = false; };
  }, [online, reloadKey, workspace]);

  if (!online) return <EmptyState title="引擎未连接" description="连接后可浏览用例目录。" />;
  if (!workspace) return <EmptyState title="还没有工作区" description="在左上角工作区菜单里新建一个工作区。" />;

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
  if (source.bound?.error && !rows.length && !loading) {
    return (
      <EmptyState
        title="读取用例源失败"
        description={<span role="alert">{source.bound.error}</span>}
        action={configure}
      />
    );
  }
  if (!source.bound && !rows.length && !loading) {
    return (
      <EmptyState
        icon={<FileCode2 size={32} strokeWidth={1.75} />}
        title={source.hasSources ? "当前工作区未绑定用例源" : "还没有用例目录源"}
        description={source.hasSources
          ? "在「扩展 → 来源」中选择当前工作区的用例源。"
          : "添加一个用例目录源，再将它绑定到当前工作区。"}
        action={configure}
      />
    );
  }

  return (
    <section className="market-section">
      {!source.bound && (
        <div className="market-case-notice" role="status">
          <div className="market-case-notice-copy">
            <ShieldAlert size={17} strokeWidth={1.75} />
            <p>当前工作区未绑定用例源，以下仅显示已安装用例包；仍可检查状态并移除。</p>
          </div>
          {configure}
        </div>
      )}
      {source.bound?.error && (
        <div className="market-case-notice" role="alert">
          <div className="market-case-notice-copy">
            <ShieldAlert size={17} strokeWidth={1.75} />
            <p>读取用例源失败：{source.bound.error}。已安装用例包仍可检查状态并移除。</p>
          </div>
          {configure}
        </div>
      )}
      <div className="market-toolbar market-case-toolbar">
        <Input
          aria-label="搜索用例包"
          icon={<Search size={15} strokeWidth={1.75} />}
          placeholder="搜索用例包、作者或适用 App"
          value={query}
          onChange={event => setQuery(event.target.value)}
        />
        <div className="market-case-toolbar-actions">
          <span className="market-toolbar-count">
            {search ? `${visibleRows.length} / ${rows.length} 个用例包` : `${rows.length} 个用例包`}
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
          title={search ? "没有匹配的用例包" : "当前用例源暂无用例"}
          description={search
            ? "换一个关键词，或清空搜索。"
            : "可在「扩展 → 来源」中查看或切换当前工作区的用例源。"}
          action={search
            ? <Button size="sm" onClick={() => setQuery("")}>清空搜索</Button>
            : configure}
        />
      )}
      <div className="market-list">
        {visibleRows.map(row => (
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
              <span>{row.detail.apps.join(" · ") || "适用 App 未声明"}</span>
              <span>{row.detail.platforms.map(platformLabel).join(" · ") || "平台未声明"}</span>
              <span>{row.detail.dependencies.length} 个依赖 · {row.detail.files.length} 个文件</span>
              {source.bound && row.detail.entry.sourceId !== source.bound.sourceId && (
                <span>来源：{sourceLabel(row.detail.entry.sourceId)}</span>
              )}
            </div>
          </article>
        ))}
      </div>
      {selectedRow && (
        <CaseDetailDrawer
          key={selectedRow.key}
          row={selectedRow}
          workspace={workspace}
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
