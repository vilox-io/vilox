import { call } from "../../bridge";
import type { InstalledPlugin, ProviderChoice } from "../../generated/protocol";
import { Fragment, useState, useEffect, type ReactNode } from "react";
import { ExternalLink, TriangleAlert } from "lucide-react";
import { Badge, Button, Drawer } from "../../ui";
import type { MarketAction, MarketCheckResult } from "./api";
import {
  ConfigStatusBadge,
  PluginHealthBadges,
} from "./PluginBadges";
import { PluginConfigForm } from "./PluginConfigForm";
import {
  dependencyKindLabel,
  displayRevision,
  effectLabel,
  groupComponents,
  pluginKindLabel,
  sourceFor,
  sourceKindLabel,
  type MarketPackageView,
  type MarketSource,
  type PluginConfigStatus,
} from "./market";
import {
  checkIssueReason,
  isEnabledInWorkspace,
  packageTargetVersion,
  primaryPluginAction,
} from "./pluginView";

const EFFECT_TONE = {
  read: "muted",
  write: "info",
  execute: "warn",
  admin: "err",
} as const;

function safeExternalUrl(value: string) {
  if (!value) return "";
  try {
    const url = new URL(value);
    return url.protocol === "https:" || url.protocol === "http:"
      ? url.toString()
      : "";
  } catch {
    return "";
  }
}

function DetailSection({
  title,
  aside,
  children,
}: {
  title: string;
  aside?: ReactNode;
  children: ReactNode;
}) {
  return (
    <section className="catalog-detail-section">
      <div className="plugin-section-head">
        <h3>{title}</h3>
        {aside}
      </div>
      {children}
    </section>
  );
}

export interface PluginDetailProps {
  pkg?: MarketPackageView;
  sources: MarketSource[];
  check?: MarketCheckResult;
  config?: PluginConfigStatus;
  workspace: string;
  workspaceName?: string;
  refreshing: boolean;
  toggling?: boolean;
  onClose: () => void;
  onAction: (action: MarketAction) => void;
  onRemove: () => void;
  onToggle: () => void;
  onRefresh: () => void;
  onOpenSources: () => void;
  onOpenEnv: () => void;
}

function ProviderSelection({ workspace, plugin }: { workspace: string; plugin: InstalledPlugin }) {
  const [choices, setChoices] = useState<ProviderChoice[]>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  useEffect(() => {
    let active = true;
    call("plugin.providers", workspace, {}).then(
      rows => { if (active) setChoices(rows); },
      cause => { if (active) setError(String(cause)); },
    );
    return () => { active = false; };
  }, [workspace]);

  async function select(id: ProviderChoice["id"], clear: boolean) {
    setBusy(true);
    setError("");
    try {
      setChoices(await call("plugin.select", workspace, clear ? { id } : { id, pluginId: plugin.id }));
    } catch (cause) {
      setError(String(cause));
    } finally {
      setBusy(false);
    }
  }

  return <>
    {error && <p role="alert">{error}</p>}
    {plugin.actions?.map(({ provides }) => {
      if (!provides) return null;
      const { id, version, matchRange } = provides;
      const current = choices?.find(item => item.id === id)?.pluginId;
      const selected = current === plugin.id;
      return <div className="plugin-capability-item" key={id}>
        <div className="plugin-capability-copy">
          <strong>{id === "vision.ocr" ? "文字识别" : "模板匹配"} · v{version}</strong>
          {matchRange && <span>支持行内子串定位</span>}
          {choices && <p>工作区选择 · {current ?? "未指定"}</p>}
        </div>
        <Button variant="secondary" size="sm" disabled={!choices || busy || (!selected && (!plugin.enabled || !!plugin.problem))}
          onClick={() => void select(id, selected)}>
          {selected ? "清除选择" : "在此工作区使用"}
        </Button>
      </div>;
    })}
  </>;
}

export function PluginDetail({
  pkg,
  sources,
  check,
  config,
  workspace,
  workspaceName,
  refreshing,
  toggling = false,
  onClose,
  onAction,
  onRemove,
  onToggle,
  onRefresh,
  onOpenSources,
  onOpenEnv,
}: PluginDetailProps) {
  if (!pkg) return null;
  const plugin = pkg.installedPlugin;
  const source = sourceFor(pkg.sourceId, sources);
  const sourceKnown = sources.some((candidate) => candidate.id === source.id);
  const groups = groupComponents(pkg);
  const problem = plugin?.problem?.trim() ?? "";
  const checkProblem = checkIssueReason(check);
  const targetVersion = packageTargetVersion(pkg);
  const hasWorkspace = Boolean(workspace);
  const enabled = isEnabledInWorkspace(pkg);
  const settingsFields = plugin?.settings ?? [];
  const canConfigure = Boolean(
    plugin && hasWorkspace && enabled && !problem && settingsFields.length > 0,
  );
  const editableSettingKeys = new Set(
    canConfigure ? settingsFields.map((field) => field.key) : [],
  );
  const sourceUrl = safeExternalUrl(pkg.sourceUrl);
  const primaryAction = primaryPluginAction(pkg, check);
  const meta: Array<{ label: string; value: ReactNode }> = [
    {
      label: "状态",
      value: (
        <>
          <Badge tone={pkg.installed ? "ok" : "muted"}>
            {pkg.installed ? "已安装" : "未安装"}
          </Badge>
          <PluginHealthBadges pkg={pkg} check={check} />
        </>
      ),
    },
  ];
  if (plugin) {
    meta.push({ label: "已安装版本", value: plugin.version || "未声明版本" });
    if (check?.status === "update") {
      meta.push({
        label: "可更新",
        value:
          pkg.version && pkg.version !== plugin.version
            ? pkg.version
            : "目录内容有变更",
      });
    } else if (pkg.version && pkg.version !== plugin.version) {
      meta.push({ label: "目录版本", value: pkg.version });
    }
    if (check?.entry.revision) {
      meta.push({
        label: "安装基线",
        value: <code>{check.entry.revision}</code>,
      });
    }
  } else {
    meta.push({ label: "目录版本", value: pkg.version || "未声明版本" });
  }
  if (pkg.revision) {
    meta.push({
      label: "目录修订",
      value: <code>{pkg.revision}</code>,
    });
  }
  meta.push({
    label: "来源",
    value: (
      <>
        <span>{source.name}</span>
        {sourceKnown && source.kind !== "local" && (
          <Badge tone={source.kind === "repository" ? "info" : "muted"}>
            {sourceKindLabel(source.kind)}
          </Badge>
        )}
      </>
    ),
  });
  if (source.ref) meta.push({ label: "目录分支", value: source.ref });
  if (plugin) {
    meta.push({
      label: "插件类型",
      value:
        pluginKindLabel(plugin.kind)
        + (plugin.family?.name ? ` · ${plugin.family.name}` : ""),
    });
    if (pkg.category && !plugin.family?.name) {
      meta.push({ label: "分类", value: pkg.category });
    }
  } else if (pkg.category) {
    meta.push({ label: "分类", value: pkg.category });
  }
  if (pkg.author) meta.push({ label: "作者", value: pkg.author });

  const installedDirectory = plugin?.directory || pkg.directory;
  if (plugin) {
    if (installedDirectory) {
      meta.push({
        label: "安装目录",
        value: <code>{installedDirectory}</code>,
      });
    }
    if (pkg.directory && pkg.directory !== installedDirectory) {
      meta.push({
        label: "包目录",
        value: <code>{pkg.directory}</code>,
      });
    }
  } else if (pkg.directory) {
    meta.push({ label: "包目录", value: <code>{pkg.directory}</code> });
  }
  if (plugin?.entrypoint) {
    meta.push({ label: "入口", value: <code>{plugin.entrypoint}</code> });
  }
  if (plugin?.runtime) meta.push({ label: "运行时", value: plugin.runtime });
  if (hasWorkspace) {
    meta.push({
      label: "当前工作区",
      value: (
        <>
          <span>{workspaceName || "当前工作区"}</span>
          <Badge tone={enabled ? "ok" : "muted"}>
            {!plugin
              ? "未安装"
              : enabled
                ? "已启用"
                : "未启用"}
          </Badge>
          {plugin?.entryRef.version && (
            <span>工作区版本 {plugin.entryRef.version}</span>
          )}
        </>
      ),
    });
  }

  const missingRequired = config?.missingRequired ?? [];
  const requiredItems = config
    ? [...config.env, ...config.settings].filter((item) => item.required)
    : [];
  const unknownRequired = requiredItems.filter((item) => item.set === undefined).length;
  const configItems = config
    ? [
        ...config.env.map((item) => ({
          key: "env:" + item.key,
          kind: "工作区环境变量",
          name: item.key,
          code: "",
          required: item.required,
          secret: item.secret,
          hint: item.description,
          set: item.set,
        })),
        ...config.settings.map((item) => ({
          key: "setting:" + item.key,
          kind: "工作区设置",
          name: item.label,
          code: item.key,
          required: item.required,
          secret: item.secret,
          hint: item.hint,
          set: item.set,
        })),
      ].filter((item) => {
        if (!item.key.startsWith("setting:")) return true;
        return !editableSettingKeys.has(item.code);
      })
    : [];
  const configAside =
    !plugin || !config?.hasRequirements ? undefined : missingRequired.length > 0 ? (
      <Badge tone="err">缺 {missingRequired.length} 项必需配置</Badge>
    ) : requiredItems.length === 0 ? (
      <Badge tone="muted">均为可选</Badge>
    ) : unknownRequired > 0 ? (
      <Badge tone="muted">{unknownRequired} 项状态未知</Badge>
    ) : (
      <Badge tone="ok">必需配置已设置</Badge>
    );

  return (
    <Drawer
      open
      onClose={onClose}
      title={pkg.name}
      width={620}
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>关闭</Button>
          {plugin && (
            <Button
              variant="secondary"
              disabled={toggling || !hasWorkspace || Boolean(problem)}
              disabledReason={
                !hasWorkspace
                  ? "请先选择工作区"
                  : problem
                    ? "插件安装异常，无法切换启用状态"
                    : undefined
              }
              onClick={onToggle}
            >
              {toggling
                ? "正在处理…"
                : enabled
                  ? "在当前工作区停用"
                  : "在当前工作区启用"}
            </Button>
          )}
          {plugin && (
            <Button
              variant="danger"
              title="仅从当前工作区移除，磁盘上的共享制品会保留"
              onClick={onRemove}
            >
              从当前工作区移除
            </Button>
          )}
          {primaryAction && (
            <Button
              variant="primary"
              disabled={!hasWorkspace}
              disabledReason={!hasWorkspace ? "先选择工作区" : undefined}
              onClick={() => onAction(primaryAction)}
            >
              {primaryAction === "upgrade"
                ? targetVersion
                  ? `更新到 ${targetVersion}`
                  : "更新"
                : pkg.installed ? "添加到工作区" : "安装到工作区"}
            </Button>
          )}
        </>
      }
    >
      <div className="catalog-detail">
        {problem && (
          <div className="catalog-problem" role="alert">
            <TriangleAlert size={15} strokeWidth={1.75} aria-hidden="true" />
            <div className="plugin-problem-copy">
              <strong>当前安装异常</strong>
              <span>{problem}</span>
            </div>
          </div>
        )}
        {checkProblem && (
          <div className="catalog-problem" role="alert">
            <TriangleAlert size={15} strokeWidth={1.75} aria-hidden="true" />
            <div className="plugin-problem-copy">
              <strong>
                {check?.status === "removed"
                  ? "目录源已移除该插件"
                  : "目录源无法读取该插件"}
              </strong>
              <span>{checkProblem}</span>
              {plugin && <span>已安装版本仍在本地，未随目录检查移除。</span>}
              <div className="catalog-detail-actions">
                <Button
                  variant="secondary"
                  size="sm"
                  disabled={refreshing}
                  onClick={onRefresh}
                >
                  {refreshing ? "刷新中…" : "刷新目录"}
                </Button>
                <Button variant="ghost" size="sm" onClick={onOpenSources}>
                  管理目录源
                </Button>
              </div>
            </div>
          </div>
        )}
        <p className="catalog-detail-description">
          {pkg.description || "发布方未提供说明"}
        </p>
        <dl className="catalog-meta">
          {meta.map((item) => (
            <Fragment key={item.label}>
              <dt>{item.label}</dt>
              <dd>{item.value}</dd>
            </Fragment>
          ))}
        </dl>
        {plugin && (
          <p className="catalog-muted">
            从当前工作区移除只解除当前工作区的插件选择，磁盘上的共享制品会保留，其他工作区不受影响。
          </p>
        )}

        <DetailSection title="适用平台与制品">
          {pkg.variants.length ? (
            <ul className="plugin-variant-list">
              {pkg.variants.map((variant, index) => (
                <li key={variant.host + ":" + variant.path + ":" + index}>
                  <Badge tone="info">{variant.host || "未声明平台"}</Badge>
                  <code>{variant.path || "未声明路径"}</code>
                  {variant.version && (
                    <span className="catalog-muted">版本 {variant.version}</span>
                  )}
                </li>
              ))}
            </ul>
          ) : (
            <p className="catalog-muted">
              {plugin
                ? "本机安装条目未携带平台变体信息。"
                : "目录条目未声明平台变体。"}
            </p>
          )}
        </DetailSection>

        <DetailSection title="可用能力">
          {workspace && plugin?.actions?.some(action => action.provides) && (
            <ProviderSelection key={workspace + ":" + plugin.id + ":" + plugin.version} plugin={plugin} workspace={workspace} />
          )}
          {groups.length ? (
            <div className="catalog-capability-grid">
              {groups.map((group) => (
                <div className="catalog-capability-group" key={group.kind}>
                  <div className="catalog-capability-head">
                    <span>{group.label}</span>
                    <Badge tone="muted">{group.components.length}</Badge>
                  </div>
                  <ul className="catalog-capability-list">
                    {group.components.map((component, index) => (
                      <li
                        className="plugin-capability-item"
                        key={
                          component.kind
                          + ":"
                          + component.path
                          + ":"
                          + component.name
                          + ":"
                          + index
                        }
                      >
                        <div className="plugin-capability-copy">
                          <span>{component.name}</span>
                          {component.path && component.path !== component.name && (
                            <code>{component.path}</code>
                          )}
                          {component.description && (
                            <p>{component.description}</p>
                          )}
                        </div>
                        {component.effect && (
                          <Badge tone={EFFECT_TONE[component.effect]}>
                            {effectLabel(component.effect)}
                          </Badge>
                        )}
                      </li>
                    ))}
                  </ul>
                </div>
              ))}
            </div>
          ) : (
            <p className="catalog-muted">
              未声明动作、命令、解码器或其他能力。
            </p>
          )}
        </DetailSection>

        <DetailSection
          title="当前工作区配置"
          aside={configAside}
        >
          {!plugin ? (
            <p className="catalog-muted">
              在当前工作区安装并启用后，检查该工作区的环境变量与插件设置状态。
            </p>
          ) : !config?.hasRequirements
            && !canConfigure
            && settingsFields.length === 0 ? (
            <p className="catalog-muted">
              该插件未声明环境变量、工作区插件设置或其他配置项。
            </p>
          ) : (
            <>
              {!canConfigure && (config?.hasRequirements || settingsFields.length > 0) && (
                <p className="catalog-muted plugin-config-scope">
                  {hasWorkspace
                    ? `当前工作区「${workspaceName || "当前工作区"}」`
                    : "请选择工作区以查看和编辑配置。"}
                </p>
              )}
              {hasWorkspace
                && settingsFields.length > 0
                && !canConfigure
                && plugin && (
                <p className="catalog-muted plugin-config-scope">
                  {problem
                    ? "插件安装异常，修复后才能编辑当前工作区设置。"
                    : "当前工作区未启用该插件，启用后才能编辑当前工作区设置。"}
                </p>
              )}
              {missingRequired.length > 0 && (
                <div className="catalog-problem" role="alert">
                  <TriangleAlert size={15} strokeWidth={1.75} aria-hidden="true" />
                  <div className="plugin-problem-copy">
                    <strong>缺少必需配置</strong>
                    <span>{missingRequired.join("、")}</span>
                  </div>
                </div>
              )}
              {configItems.length > 0 && (
                <ul className="plugin-config-list">
                  {configItems.map((item) => (
                    <li key={item.key}>
                      <div className="plugin-config-copy">
                        <div className="plugin-config-title">
                          <Badge tone="muted">{item.kind}</Badge>
                          <span>{item.name}</span>
                          {item.code && <code>{item.code}</code>}
                          <Badge tone="muted">
                            {item.required ? "必需" : "可选"}
                          </Badge>
                          {item.secret && <Badge tone="muted">密钥</Badge>}
                        </div>
                        {item.hint && <p>{item.hint}</p>}
                      </div>
                      <ConfigStatusBadge set={item.set} required={item.required} />
                    </li>
                  ))}
                </ul>
              )}
              {canConfigure && plugin && (
                <PluginConfigForm
                  key={`${workspace}:${plugin.id}:${plugin.version}`}
                  plugin={plugin}
                  workspace={workspace}
                  workspaceName={workspaceName}
                  onSaved={onRefresh}
                />
              )}
              <div className="catalog-detail-actions">
                {(config?.env.length ?? 0) > 0 && (
                  <Button variant="ghost" size="sm" onClick={onOpenEnv}>
                    打开环境变量设置
                  </Button>
                )}
                <Button
                  variant="ghost"
                  size="sm"
                  disabled={refreshing}
                  onClick={onRefresh}
                >
                  {refreshing ? "刷新中…" : "刷新配置状态"}
                </Button>
              </div>
            </>
          )}
        </DetailSection>

        <DetailSection title="依赖与权限">
          {pkg.dependencies.length || pkg.requires.length ? (
            <ul className="plugin-requirement-list">
              {pkg.dependencies.map((dependency, index) => (
                <li
                  key={
                    "dep:"
                    + dependency.kind
                    + ":"
                    + dependency.name
                    + ":"
                    + index
                  }
                >
                  <Badge tone="muted">
                    {dependencyKindLabel(dependency.kind)}
                  </Badge>
                  <div className="plugin-requirement-copy">
                    <strong>{dependency.name}</strong>
                    {dependency.hint && <p>{dependency.hint}</p>}
                  </div>
                </li>
              ))}
              {pkg.requires.map((requirement, index) => {
                const revision = requirement.entry?.revision ?? "";
                const title = requirement.entry
                  ? `依赖 ${
                      requirement.entry.displayName
                      || requirement.entry.entryId
                    }${
                      requirement.entry.version
                        ? ` ${requirement.entry.version}`
                        : ""
                    }`
                  : "依赖约束";
                const detail = requirement.versionConstraint
                  ? `版本约束 ${requirement.versionConstraint}`
                  : "";
                return (
                  <li
                    key={
                      "req:" + index + ":" + (requirement.entry?.entryId ?? "")
                    }
                  >
                    <Badge tone={requirement.optional ? "muted" : "info"}>
                      {requirement.optional ? "可选" : "必需"}
                    </Badge>
                    <div className="plugin-requirement-copy">
                      <strong>{title}</strong>
                      {(detail || revision) && (
                        <p>
                          {detail}
                          {detail && revision ? " · " : ""}
                          {revision && (
                            <>
                              基线{" "}
                              <code title={revision} aria-label={revision}>
                                {displayRevision(revision)}
                              </code>
                            </>
                          )}
                        </p>
                      )}
                      {requirement.permissions
                        && requirement.permissions.length > 0 && (
                        <div className="plugin-permission-list">
                          {requirement.permissions.map((permission, index) => (
                            <Badge
                              key={permission + ":" + index}
                              tone="warn"
                            >
                              {permission}
                            </Badge>
                          ))}
                        </div>
                      )}
                    </div>
                  </li>
                );
              })}
            </ul>
          ) : (
            <p className="catalog-muted">未声明额外依赖或权限。</p>
          )}
        </DetailSection>

        <DetailSection
          title="来源"
          aside={
            <Button variant="ghost" size="sm" onClick={onOpenSources}>
              管理目录源
            </Button>
          }
        >
          {source.repository ? (
            <p className="catalog-detail-path">
              <code>{source.repository}</code>
            </p>
          ) : source.id === "local" ? (
            <p className="catalog-muted">本机安装，不由目录源管理。</p>
          ) : (
            <p className="catalog-muted">
              来源未声明仓库地址（{source.id}）。
            </p>
          )}
          {source.ref && <p className="catalog-muted">分支：{source.ref}</p>}
          {source.revision && (
            <p className="catalog-detail-path">
              来源修订 <code>{source.revision}</code>
            </p>
          )}
          {source.error && !checkProblem && (
            <div className="catalog-problem" role="alert">
              <TriangleAlert size={15} strokeWidth={1.75} aria-hidden="true" />
              <span>{source.error}</span>
            </div>
          )}
          {sourceUrl && (
            <div className="catalog-detail-actions">
              <Button
                variant="ghost"
                size="sm"
                icon={<ExternalLink size={14} strokeWidth={1.75} />}
                onClick={() =>
                  window.open(sourceUrl, "_blank", "noopener,noreferrer")
                }
              >
                打开仓库
              </Button>
            </div>
          )}
        </DetailSection>
      </div>
    </Drawer>
  );
}
