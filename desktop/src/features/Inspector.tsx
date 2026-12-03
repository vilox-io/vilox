import { useState, type ReactNode } from "react";
import { Braces, Copy, ScanSearch, ShieldAlert } from "lucide-react";
import type { Observation, UINode } from "../generated/protocol";
import { nativeNodes } from "../native-selection";
import { inspectableBounds, selectorSuggestions } from "../inspector";
import { Badge, Banner, Button, EmptyState, StatusDot, toast } from "../ui";
import "../styles/inspector.css";

export function InspectorToolbar({ children }: { children?: ReactNode }) {
  return (
    <div className="inspector-toolbar" role="toolbar">
      {children}
    </div>
  );
}

export function InspectorElementTree({
  nodes,
  selectedId,
  onSelect,
  disabled,
}: {
  nodes: UINode[];
  selectedId?: string;
  onSelect: (nodeId: string) => void;
  disabled?: boolean;
}) {
  return (
    <ul className="tree-list" aria-label="元素树">
      {nodes.map((node) => (
        <li key={node.nodeId}>
          <button
            type="button"
            className={selectedId === node.nodeId ? "selected" : ""}
            disabled={disabled}
            onClick={() => onSelect(node.nodeId)}
          >
            {node.id || node.class || node.nodeId} {node.text}
          </button>
        </li>
      ))}
    </ul>
  );
}

export function InspectorOverlay({
  observation,
  selected,
  choose,
}: {
  observation: Observation;
  selected?: string;
  choose: (nodeId: string) => void;
}) {
  const [hovered, setHovered] = useState("");
  const size = observation.viewport.physicalSize;
  if (
    !Array.isArray(size) ||
    size.length !== 2 ||
    size.some(
      (value) =>
        typeof value !== "number" || !Number.isFinite(value) || value <= 0,
    )
  )
    return null;
  return (
    <svg
      className="inspector-overlay"
      data-testid="inspector-overlay"
      viewBox={`0 0 ${size[0]} ${size[1]}`}
      preserveAspectRatio="xMidYMid meet"
      role="group"
      aria-label="当前采集画面的元素框"
    >
      {nativeNodes(observation.tree ?? [])
        .filter(inspectableBounds)
        .map((node, index) => (
          <rect
            key={node.nodeId + ":" + index}
            data-node-id={node.nodeId}
            x={node.bounds[0]}
            y={node.bounds[1]}
            width={node.bounds[2] - node.bounds[0]}
            height={node.bounds[3] - node.bounds[1]}
            className={
              selected === node.nodeId
                ? "selected"
                : hovered === node.nodeId
                  ? "hovered"
                  : ""
            }
            tabIndex={0}
            role="button"
            aria-label={node.id || node.label || node.class || node.nodeId}
            onPointerEnter={() => setHovered(node.nodeId)}
            onPointerLeave={() => setHovered("")}
            onPointerDown={(event) => event.stopPropagation()}
            onClick={(event) => {
              event.stopPropagation();
              choose(node.nodeId);
            }}
            onKeyDown={(event) => {
              if (event.key === "Enter" || event.key === " ") {
                event.preventDefault();
                event.stopPropagation();
                choose(node.nodeId);
              }
            }}
          >
            <title>{node.id || node.label || node.class || node.nodeId}</title>
          </rect>
        ))}
    </svg>
  );
}

export function InspectorProperties({
  observation,
  selected,
}: {
  observation: Observation;
  selected: UINode | null;
}) {
  const [notice, setNotice] = useState("");
  if (!selected)
    return (
      <section
        className="inspector-panel inspector-panel--empty"
        data-testid="inspector-selection"
      >
        <div className="inspector-panel-head">
          <h3>属性</h3>
          <Badge tone="muted">未选择</Badge>
        </div>
        <EmptyState
          icon={<ScanSearch size={32} strokeWidth={1.75} />}
          title="选择一个元素"
          description="点击画面或元素树查看属性与定位建议。"
        />
      </section>
    );
  const suggestions = selectorSuggestions(observation, selected);
  return (
    <section
      className="inspector-panel inspector-selection"
      data-testid="inspector-selection"
    >
      <div className="inspector-panel-head">
        <h3>属性</h3>
        <StatusDot tone="info" label="已选择" />
      </div>
      <div className="inspector-element-title">
        <span className="inspector-element-icon" aria-hidden="true">
          <Braces size={16} strokeWidth={1.75} />
        </span>
        <div>
          <strong>
            {selected.id || selected.label || selected.class || selected.nodeId}
          </strong>
          <code>{selected.nodeId}</code>
        </div>
      </div>
      <dl className="inspector-properties">
        <div>
          <dt>App</dt>
          <dd>{observation.appContext}</dd>
        </div>
        <div>
          <dt>采集</dt>
          <dd>#{observation.captureSeq}</dd>
        </div>
        <div>
          <dt>范围</dt>
          <dd>{selected.bounds.join(", ")}</dd>
        </div>
        <div>
          <dt>节点</dt>
          <dd>
            <code>{selected.nodeId}</code>
          </dd>
        </div>
        <div>
          <dt>类型</dt>
          <dd>{selected.class || "—"}</dd>
        </div>
        <div>
          <dt>文本</dt>
          <dd>{selected.text || "—"}</dd>
        </div>
      </dl>
      {selected.inputProtection === "protected" && (
        <Banner tone="warn">
          <ShieldAlert size={16} strokeWidth={1.75} />{" "}
          受保护控件，不生成文本定位或断言。
        </Banner>
      )}
      {!observation.treeComplete && (
        <Banner tone="warn">元素树不完整，无法确认选择器唯一。</Banner>
      )}
      <div className="inspector-section-head">
        <h4>定位</h4>
        <span className="settings-note">{suggestions.length} 个候选</span>
      </div>
      {!suggestions.length ? (
        <EmptyState
          icon={<ScanSearch size={32} strokeWidth={1.75} />}
          title="没有可移植定位"
          description="不会把节点句柄或坐标复制成回放定位。"
        />
      ) : (
        <div className="inspector-suggestions">
          {suggestions.map((suggestion) => (
            <div className="selector-suggestion" key={suggestion.source}>
              <div className="selector-suggestion-head">
                <code>{suggestion.source}</code>
                <span data-testid="selector-certainty">
                  <Badge tone={suggestion.unique ? "ok" : "warn"}>
                    {suggestion.unique ? "唯一" : "未确认"}
                  </Badge>
                </span>
              </div>
              <div className="selector-suggestion-foot">
                <span
                  className={
                    suggestion.unique ? "success-text" : "settings-note"
                  }
                >
                  {suggestion.unique
                    ? "当前完整树内唯一"
                    : `${suggestion.count} 个已知匹配${suggestion.unknown ? ` · ${suggestion.unknown} 个未知` : ""}`}
                </span>
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  icon={<Copy size={16} strokeWidth={1.75} />}
                  disabled={!suggestion.unique}
                  onClick={() => {
                    void navigator.clipboard.writeText(suggestion.source).then(
                      () => toast("已复制 TypeScript 定位", "ok"),
                      () => {
                        setNotice("剪贴板写入失败，请手动复制。");
                        toast("剪贴板写入失败", "err");
                      },
                    );
                  }}
                >
                  复制
                </Button>
              </div>
            </div>
          ))}
        </div>
      )}
      {notice && <Banner tone="info">{notice}</Banner>}
      <div className="inspector-facts">
        <div className="inspector-section-head">
          <h4>元素数据</h4>
          <Badge tone="muted">只读</Badge>
        </div>
        <pre>
          {JSON.stringify(
            selected,
            (_key, value) => (_key === "children" ? undefined : value),
            2,
          )}
        </pre>
      </div>
    </section>
  );
}

export function InspectorSelection(props: {
  observation: Observation;
  selected: UINode | null;
}) {
  return <InspectorProperties {...props} />;
}
