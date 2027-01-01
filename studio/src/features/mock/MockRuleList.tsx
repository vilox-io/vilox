import { useMemo } from "react";
import { Ellipsis, Pause, Play, Plus, Search, Star, Trash2, X } from "lucide-react";
import { Menu } from "../../ui";
import type { MockRule } from "../../generated/protocol";
import type { MockList } from "./rpc";
import { activeScene, responseKindLabel, selectedResponseId } from "./model";

export type RuleAction = "rename" | "duplicate" | "delete";

export function MockSceneBar({
  library,
  stale,
  appName,
  query,
  onlyEnabled,
  onQuery,
  onOnlyEnabled,
  onActivate,
  onNew,
  onDelete,
  onTogglePaused,
}: {
  library: MockList;
  stale: boolean;
  appName?: string;
  query: string;
  onlyEnabled: boolean;
  onQuery: (value: string) => void;
  onOnlyEnabled: (value: boolean) => void;
  onActivate: (name: string) => void;
  onNew: () => void;
  onDelete: (name: string) => void;
  onTogglePaused: () => void;
}) {
  const scene = activeScene(library);
  return (
    <div className="mock-scene-bar">
      <div className="mock-scene-row">
        <label className="mock-scene-select">
          <span>场景</span>
          <select
            disabled={stale}
            value={stale ? "" : scene?.name ?? ""}
            onChange={(event) => onActivate(event.target.value)}
            aria-label={appName ? `${appName} 的 Mock 场景` : "Mock 场景"}
          >
            {stale && <option value="">待刷新</option>}
            {library.scenes.map((item) => (
              <option key={item.sceneId} value={item.name}>
                {item.name}
              </option>
            ))}
          </select>
        </label>
        <button
          type="button"
          className="mock-icon-button"
          title="新建场景"
          disabled={stale}
          aria-label="新建场景"
          onClick={onNew}
        >
          <Plus size={15} strokeWidth={1.75} />
        </button>
        <Menu
          ariaLabel="场景更多操作"
          trigger={<Ellipsis size={15} strokeWidth={1.75} />}
          items={[
            {
              label: <><Trash2 size={13} strokeWidth={1.75} /> 删除当前场景</>,
              onSelect: () => scene && onDelete(scene.name),
              danger: true,
              disabledReason: stale ? "请先刷新规则" : library.scenes.length <= 1 ? "至少保留一个场景" : undefined,
            },
          ]}
        />
        <span className="mock-toolbar-spacer" />
        <button
          type="button"
          className="mock-text-button"
          onClick={onTogglePaused}
          disabled={stale || !scene}
        >
          {scene?.paused ? <Play size={14} strokeWidth={1.75} /> : <Pause size={14} strokeWidth={1.75} />}
          {scene?.paused ? "全部恢复" : "全部暂停"}
        </button>
      </div>
      <div className="mock-filter-row">
        <label className="mock-search">
          <Search size={14} strokeWidth={1.75} />
          <input
            type="search"
            value={query}
            placeholder="搜索规则、Host 或 Path"
            onChange={(event) => onQuery(event.target.value)}
          />
          {query && (
            <button type="button" aria-label="清除搜索" onClick={() => onQuery("")}>
              <X size={14} strokeWidth={1.75} />
            </button>
          )}
        </label>
        <button
          type="button"
          role="switch"
          aria-checked={onlyEnabled}
          className="mock-check-toggle"
          onClick={() => onOnlyEnabled(!onlyEnabled)}
        >
          <span className={"mock-switch" + (onlyEnabled ? " is-on" : "")} aria-hidden="true">
            <span />
          </span>
          只看开启
        </button>
      </div>
    </div>
  );
}

export function MockRuleList({
  library,
  stale,
  query,
  onlyEnabled,
  selectedRuleId,
  onSelect,
  onToggleRule,
  onResponse,
  onStar,
  onAction,
}: {
  library: MockList;
  stale: boolean;
  query: string;
  onlyEnabled: boolean;
  selectedRuleId: string;
  onSelect: (ruleId: string) => void;
  onToggleRule: (rule: MockRule, enabled: boolean) => void;
  onResponse: (rule: MockRule, responseId: string | null) => void;
  onStar: (rule: MockRule) => void;
  onAction: (rule: MockRule, action: RuleAction) => void;
}) {
  const scene = activeScene(library);
  const needle = query.trim().toLowerCase();
  const groups = useMemo(() => {
    const visible = library.rules.filter((rule) => {
      if (onlyEnabled && !selectedResponseId(scene, rule.ruleId)) return false;
      if (!needle) return true;
      return [rule.name ?? "", rule.match.method, rule.match.host, rule.match.path].some((value) =>
        value.toLowerCase().includes(needle),
      );
    });
    const map = new Map<string, MockRule[]>();
    for (const rule of visible) {
      const key = rule.match.host || "未指定 Host";
      map.set(key, [...(map.get(key) ?? []), rule]);
    }
    return [...map.entries()].sort(([left], [right]) => left.localeCompare(right));
  }, [library.rules, needle, onlyEnabled, scene]);

  if (!groups.length) {
    return (
      <div className="mock-list-empty">
        {library.rules.length ? "没有匹配的规则" : "抓一条请求,点“Mock 这个”创建第一份响应"}
      </div>
    );
  }

  return (
    <div className="mock-rule-groups">
      {groups.map(([host, rules]) => (
        <section className="mock-rule-group" key={host}>
          <header className="mock-rule-host">
            <span className="mock-host-dot" />
            <strong>{host}</strong>
            <span>{rules.length}</span>
          </header>
          {rules.map((rule) => {
            const selected = selectedResponseId(scene, rule.ruleId);
            const response = selected ? rule.responses.find((item) => item.responseId === selected) : null;
            return (
              <div
                className={"mock-rule-row" + (selectedRuleId === rule.ruleId ? " is-selected" : "")}
                key={rule.ruleId}
                role="button"
                tabIndex={0}
                onClick={() => onSelect(rule.ruleId)}
                onKeyDown={(event) => {
                  if (event.target === event.currentTarget && (event.key === "Enter" || event.key === " ")) {
                    event.preventDefault();
                    onSelect(rule.ruleId);
                  }
                }}
              >
                <button
                  type="button"
                  className={"mock-star" + (rule.starred ? " is-on" : "")}
                  title={rule.starred ? "取消星标" : "星标规则"}
                  aria-label={rule.starred ? "取消星标" : "星标规则"}
                  onClick={(event) => {
                    event.stopPropagation();
                    onStar(rule);
                  }}
                >
                  <Star size={14} strokeWidth={1.75} fill={rule.starred ? "currentColor" : "none"} />
                </button>
                <div className="mock-rule-main">
                  <div className="mock-rule-name">{rule.name || rule.match.path}</div>
                  <div className="mock-rule-match">
                    <span className={"mock-method " + rule.match.method.toLowerCase()}>
                      {rule.match.method || "—"}
                    </span>
                    <code>{rule.match.path || "/"}</code>
                  </div>
                </div>
                <button
                  type="button"
                  role="switch"
                  aria-label={`启用 ${rule.name || rule.match.path}`}
                  disabled={stale}
                  aria-checked={!!selected}
                  className={"mock-switch" + (selected ? " is-on" : "")}
                  title={scene?.paused ? "场景已暂停，恢复时按当前选择生效" : selected ? "暂停这条规则" : "开启这条规则"}
                  onClick={(event) => {
                    event.stopPropagation();
                    onToggleRule(rule, !selected);
                  }}
                >
                  <span />
                </button>
                <span className="mock-response-cell">
                  <select
                    className="mock-response-select"
                    disabled={stale}
                    value={selected ?? ""}
                    aria-label={`${rule.name || rule.match.path} 的响应`}
                    onClick={(event) => event.stopPropagation()}
                    onChange={(event) => onResponse(rule, event.target.value || null)}
                  >
                    <option value="">不改</option>
                    {rule.responses.map((item) => (
                      <option key={item.responseId} value={item.responseId}>
                        {item.name}
                      </option>
                    ))}
                  </select>
                  <span className={"mock-response-kind" + (response ? "" : " is-muted")}>
                    {response ? responseKindLabel(response) : "不改"}
                  </span>
                </span>
                <span className="mock-hits" title="当前场景生效后命中次数">
                  {rule.hits ?? 0}
                  <small>次</small>
                </span>
                <span onClick={(event) => event.stopPropagation()}>
                  <Menu
                    ariaLabel="规则更多操作"
                    trigger={<Ellipsis size={15} strokeWidth={1.75} />}
                    items={[
                      { label: "重命名", onSelect: () => onAction(rule, "rename") },
                      {
                        label: "复制为新响应",
                        onSelect: () => onAction(rule, "duplicate"),
                        disabledReason: stale ? "请先刷新规则" : response ? undefined : "先选择一份响应",
                      },
                      { label: "删除规则", onSelect: () => onAction(rule, "delete"), danger: true },
                    ]}
                  />
                </span>
              </div>
            );
          })}
        </section>
      ))}
    </div>
  );
}
