import { useEffect, useMemo, useRef, useState } from "react";
import { Braces, ChevronRight, Copy, ScanSearch, ShieldAlert } from "lucide-react";
import type { UINode } from "../generated/protocol";
import { nativeNodes } from "../native-selection";
import { Badge, Banner, Button, EmptyState, StatusDot, toast } from "../ui";
import "../styles/inspector.css";

/* ================= 控件几何与定位逻辑 ================= */

function known(node: UINode, field: "id" | "text" | "label"): boolean {
  const value = node[field];
  return !node.unavailableFields?.includes(field) && typeof value === "string" && value !== "";
}

function exact(text: string) {
  return JSON.stringify(text);
}

export function inspectableBounds(node: UINode): boolean {
  return node.bounds.length === 4 && node.bounds.every(Number.isFinite) &&
    node.bounds[2] > node.bounds[0] && node.bounds[3] > node.bounds[1];
}

/**
 * 命中某一点的最深层控件。优先取面积最小的叶子,
 * 这样按钮里的文案/图标优先于整行容器被选中;
 * 若该点没有叶子覆盖(点在容器空白处),回退到面积最小的覆盖容器,
 * 保证点在行/卡片空白处也能选中对应区块而不是落空。
 */
export function hitTestNode(nodes: UINode[], x: number, y: number): UINode | null {
  let leaf: UINode | null = null;
  let leafArea = Infinity;
  let container: UINode | null = null;
  let containerArea = Infinity;
  const visit = (node: UINode) => {
    if (!inspectableBounds(node)) return;
    const [left, top, right, bottom] = node.bounds;
    if (x < left || y < top || x >= right || y >= bottom) return;
    const area = (right - left) * (bottom - top);
    const kids = node.children ?? [];
    if (kids.length) {
      if (area < containerArea) {
        container = node;
        containerArea = area;
      }
      kids.forEach(visit);
    } else if (area < leafArea) {
      leaf = node;
      leafArea = area;
    }
  };
  nodes.forEach(visit);
  return leaf ?? container;
}

export type SelectorCandidate = {
  /** 定位手段分类,用于图标与排序说明。 */
  kind: "id" | "label" | "text" | "id-text" | "coordinates";
  /** 复制给用户的 TypeScript 表达式。 */
  source: string;
  /** 该表达式在树内的确定命中数。 */
  count: number;
  /** 平台未提供字段、无法判断是否匹配的节点数。 */
  unknown: number;
  unique: boolean;
  note: string;
};

type InspectionTree = { tree?: UINode[]; treeComplete?: boolean };
type Predicate = { field: "id" | "text" | "label"; value: string };

/**
 * 统计一组条件在树内的命中情况。字段缺失(unavailableFields)的节点
 * 不计入确定命中,单独归为 unknown,避免把「平台没给」当成「不匹配」。
 */
function countWhere(nodes: UINode[], predicates: Predicate[]) {
  let count = 0, unknown = 0;
  for (const candidate of nodes) {
    let excluded = false, uncertain = false;
    for (const { field, value } of predicates) {
      if (candidate.unavailableFields?.includes(field)) {
        uncertain = true;
      } else if (candidate[field] !== value) {
        excluded = true;
        break;
      }
    }
    if (excluded) continue;
    if (uncertain) unknown++;
    else count++;
  }
  return { count, unknown };
}

/**
 * 生成定位候选,优先级 resourceId > 无障碍 label > 可见文本 > id+text > 坐标。
 * 跳过平台没提供或被保护隐藏的字段,让 iOS/鸿蒙静默降级。
 * 表达式使用 worker 语义定位 API getByTestId/getByLabel/getByText,
 * 文本默认精确匹配,与用例里手写定位的行为一致。
 */
export function selectorCandidates(observation: InspectionTree, node: UINode): SelectorCandidate[] {
  const nodes = nativeNodes(observation.tree ?? []);
  const complete = observation.treeComplete === true;
  const protectedInput = node.inputProtection === "protected";
  const out: SelectorCandidate[] = [];

  const finish = (
    kind: SelectorCandidate["kind"],
    source: string,
    predicates: Predicate[],
    note: string,
  ) => {
    const { count, unknown } = countWhere(nodes, predicates);
    out.push({ kind, source, count, unknown, unique: complete && count === 1, note });
  };

  const hasId = known(node, "id");
  const hasLabel = known(node, "label") && !protectedInput;
  const hasText = known(node, "text") && !protectedInput;

  if (hasId) {
    finish("id", `context.ui.getByTestId(${exact(node.id!)})`,
      [{ field: "id", value: node.id! }], "resourceId,跨语言最稳定");
  }
  if (hasLabel) {
    finish("label", `context.ui.getByLabel(${exact(node.label!)})`,
      [{ field: "label", value: node.label! }], "无障碍标签,适合读屏语义");
  }
  if (hasText) {
    finish("text", `context.ui.getByText(${exact(node.text!)})`,
      [{ field: "text", value: node.text! }], "可见文本,易受文案改动影响");
  }
  if (hasId && hasText) {
    finish("id-text",
      `context.ui.locator({ id: ${exact(node.id!)}, text: ${exact(node.text!)} })`,
      [{ field: "id", value: node.id! }, { field: "text", value: node.text! }],
      "resourceId + 文本双重确认");
  }
  if (!out.length && inspectableBounds(node)) {
    const x = Math.round((node.bounds[0] + node.bounds[2]) / 2);
    const y = Math.round((node.bounds[1] + node.bounds[3]) / 2);
    out.push({
      kind: "coordinates",
      source: `点击坐标 (${x}, ${y})`,
      count: 0,
      unknown: 0,
      unique: false,
      note: "该控件缺少可移植定位字段,只能按坐标点击,分辨率变化会失效",
    });
  }
  return out;
}

/* ================= 快照与组件 ================= */

export type InspectionSnapshot = {
  appId: string;
  tree: UINode[];
  treeComplete: boolean;
  width: number;
  height: number;
  /** observe 返回的截图 data URL,检查模式下的静态底图。 */
  image?: string;
  capturedAt: string;
  source?: "live" | "run-evidence";
  stale?: boolean;
  observationId?: string;
  runId?: string;
  casePath?: string;
  caseId?: string;
};

export function inspectorNodes(nodes: UINode[]): UINode[] {
  return nodes.flatMap(node => [node, ...inspectorNodes(node.children ?? [])]);
}

function nodeLabel(node: UINode): string {
  if (node.text) return node.text;
  if (node.id) return node.id.split("/").pop() || node.id;
  if (node.label) return node.label;
  if (node.class) return node.class.split(".").pop() || node.class;
  return node.typeName || node.nodeId;
}

function nodeType(node: UINode): string {
  const raw = node.class || node.typeName || "";
  return raw.split(".").pop() || raw || "节点";
}

/* ---------------- 控件树 ---------------- */

function TreeNode({
  node,
  depth,
  selectedId,
  onSelect,
  expanded,
  toggle,
}: {
  node: UINode;
  depth: number;
  selectedId?: string;
  onSelect: (nodeId: string) => void;
  expanded: Set<string>;
  toggle: (nodeId: string) => void;
}) {
  const kids = node.children ?? [];
  const open = expanded.has(node.nodeId);
  const rowRef = useRef<HTMLButtonElement>(null);
  const isSelected = selectedId === node.nodeId;

  useEffect(() => {
    if (isSelected) rowRef.current?.scrollIntoView({ block: "nearest" });
  }, [isSelected]);

  return (
    <li role="treeitem" aria-expanded={kids.length ? open : undefined} aria-selected={isSelected}>
      <div className="tree-row" style={{ paddingLeft: depth * 14 + 6 }}>
        {kids.length ? (
          <button
            type="button"
            className="tree-caret"
            aria-label={open ? "折叠" : "展开"}
            onClick={() => toggle(node.nodeId)}
          >
            <ChevronRight size={13} strokeWidth={2} className={open ? "tree-caret-open" : ""} />
          </button>
        ) : (
          <span className="tree-caret tree-caret-leaf" aria-hidden="true" />
        )}
        <button
          ref={rowRef}
          type="button"
          className={"tree-node" + (isSelected ? " selected" : "")}
          onClick={() => onSelect(node.nodeId)}
          title={nodeType(node)}
        >
          <span className="tree-node-type">{nodeType(node)}</span>
          <span className="tree-node-label">{nodeLabel(node)}</span>
          {node.clickable && <Badge tone="info">可点</Badge>}
        </button>
      </div>
      {kids.length > 0 && open && (
        <ul role="group" className="tree-children">
          {kids.map(child => (
            <TreeNode
              key={child.nodeId}
              node={child}
              depth={depth + 1}
              selectedId={selectedId}
              onSelect={onSelect}
              expanded={expanded}
              toggle={toggle}
            />
          ))}
        </ul>
      )}
    </li>
  );
}

/**
 * 分层控件树。默认展开到第 2 层,更深的容器折叠,避免几百个节点一次铺开。
 * 选中深层节点时,调用方通过 expanded 传入其祖先链保证可见并滚动到位。
 */
export function InspectorElementTree({
  nodes,
  selectedId,
  onSelect,
  expanded,
  toggle,
}: {
  nodes: UINode[];
  selectedId?: string;
  onSelect: (nodeId: string) => void;
  expanded: Set<string>;
  toggle: (nodeId: string) => void;
}) {
  return (
    <ul className="tree-list" role="tree" aria-label="控件树">
      {nodes.map(node => (
        <TreeNode
          key={node.nodeId}
          node={node}
          depth={0}
          selectedId={selectedId}
          onSelect={onSelect}
          expanded={expanded}
          toggle={toggle}
        />
      ))}
    </ul>
  );
}

/** 收集某节点的全部祖先 nodeId,用于选中时展开并滚动定位。 */
export function ancestorIds(nodes: UINode[], targetId: string): string[] {
  const walk = (list: UINode[], trail: string[]): string[] | null => {
    for (const node of list) {
      if (node.nodeId === targetId) return trail;
      const found = walk(node.children ?? [], [...trail, node.nodeId]);
      if (found) return found;
    }
    return null;
  };
  return walk(nodes, []) ?? [];
}

/* ---------------- 截图高亮 overlay ---------------- */

/**
 * 覆盖在 observe 截图上的控件高亮层。
 * 关键约束:必须与截图共用同一个坐标系。截图/img 用 object-fit:contain
 * 居中,所以这里用相同的 viewBox + preserveAspectRatio 让 SVG 与图片像素对齐。
 * 只画框不接管点击,点击命中由 touch-surface 统一换算后走 hitTestNode。
 */
export function InspectorOverlay({
  snapshot,
  selected,
}: {
  snapshot: InspectionSnapshot;
  selected?: string;
}) {
  const [hovered, setHovered] = useState("");
  if (!snapshot.width || !snapshot.height) return null;
  return (
    <svg
      className="inspector-overlay"
      data-testid="inspector-overlay"
      viewBox={`0 0 ${snapshot.width} ${snapshot.height}`}
      preserveAspectRatio="xMidYMid meet"
      aria-hidden="true"
    >
      {inspectorNodes(snapshot.tree)
        .filter(inspectableBounds)
        .map((node, index) => {
          const isSelected = selected === node.nodeId;
          const isHovered = hovered === node.nodeId;
          return (
            <rect
              key={node.nodeId + ":" + index}
              x={node.bounds[0]}
              y={node.bounds[1]}
              width={node.bounds[2] - node.bounds[0]}
              height={node.bounds[3] - node.bounds[1]}
              className={
                isSelected ? "inspector-box selected" : isHovered ? "inspector-box hovered" : "inspector-box"
              }
              onPointerEnter={() => setHovered(node.nodeId)}
              onPointerLeave={() => setHovered("")}
            />
          );
        })}
    </svg>
  );
}

/* ---------------- 属性 + 定位面板 ---------------- */

function copyText(value: string, success: string, fail: () => void) {
  void navigator.clipboard.writeText(value).then(
    () => toast(success, "ok"),
    () => {
      fail();
      toast("剪贴板写入失败", "err");
    },
  );
}

const KIND_LABEL: Record<string, string> = {
  id: "resourceId",
  label: "无障碍",
  text: "文本",
  "id-text": "id+文本",
  coordinates: "坐标",
};

export function InspectorProperties({
  snapshot,
  selected,
}: {
  snapshot: InspectionSnapshot;
  selected: UINode | null;
}) {
  const [notice, setNotice] = useState("");
  const suggestions = useMemo(
    () => (selected ? selectorCandidates(snapshot, selected) : []),
    [snapshot, selected],
  );

  if (!selected) {
    return (
      <section className="inspector-panel inspector-panel--empty" data-testid="inspector-selection">
        <div className="inspector-panel-head">
          <h3>属性</h3>
          <Badge tone="muted">未选择</Badge>
        </div>
        <EmptyState
          icon={<ScanSearch size={32} strokeWidth={1.75} />}
          title="选择一个控件"
          description="点击画面或控件树,查看属性与定位候选。"
        />
      </section>
    );
  }

  return (
    <section className="inspector-panel inspector-selection" data-testid="inspector-selection">
      <div className="inspector-panel-head">
        <h3>属性</h3>
        <StatusDot tone="info" label="已选择" />
      </div>
      <div className="inspector-element-title">
        <span className="inspector-element-icon" aria-hidden="true">
          <Braces size={16} strokeWidth={1.75} />
        </span>
        <div>
          <strong>{selected.id || selected.label || selected.text || nodeType(selected)}</strong>
          <code>{selected.nodeId}</code>
        </div>
      </div>

      <dl className="inspector-properties">
        <div><dt>App</dt><dd>{snapshot.appId || "—"}</dd></div>
        <div><dt>类型</dt><dd>{selected.class || selected.typeName || "—"}</dd></div>
        {selected.id && <div><dt>resourceId</dt><dd><code>{selected.id}</code></dd></div>}
        {selected.text && <div><dt>文本</dt><dd>{selected.text}</dd></div>}
        {selected.label && <div><dt>无障碍标签</dt><dd>{selected.label}</dd></div>}
        <div><dt>范围</dt><dd>{selected.bounds.join(", ")}</dd></div>
      </dl>

      {selected.inputProtection === "protected" && (
        <Banner tone="warn">
          <ShieldAlert size={16} strokeWidth={1.75} /> 受保护控件,不生成文本定位或断言。
        </Banner>
      )}
      {!snapshot.treeComplete && <Banner tone="warn">控件树不完整,无法确认定位唯一。</Banner>}

      <div className="inspector-section-head">
        <h4>定位候选</h4>
        <span className="settings-note">{suggestions.length} 个</span>
      </div>
      {!suggestions.length ? (
        <EmptyState
          icon={<ScanSearch size={32} strokeWidth={1.75} />}
          title="没有可用定位"
          description="该控件没有任何可移植字段。"
        />
      ) : (
        <div className="inspector-suggestions">
          {suggestions.map(suggestion => (
            <div className="selector-suggestion" key={suggestion.kind + suggestion.source}>
              <div className="selector-suggestion-head">
                <Badge tone={suggestion.unique ? "ok" : "muted"}>{KIND_LABEL[suggestion.kind]}</Badge>
                <span data-testid="selector-certainty">
                  <Badge tone={suggestion.unique ? "ok" : "warn"}>
                    {suggestion.unique ? "唯一" : suggestion.kind === "coordinates" ? "不推荐" : "未确认"}
                  </Badge>
                </span>
              </div>
              <code className="selector-source">{suggestion.source}</code>
              <div className="selector-suggestion-foot">
                <span className={suggestion.unique ? "success-text" : "settings-note"}>
                  {suggestion.note}
                  {suggestion.count > 0 && !suggestion.unique
                    ? ` · ${suggestion.count} 个匹配${suggestion.unknown ? `,${suggestion.unknown} 个未知` : ""}`
                    : ""}
                </span>
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  icon={<Copy size={15} strokeWidth={1.75} />}
                  onClick={() =>
                    copyText(suggestion.source, "已复制定位表达式", () => setNotice("剪贴板写入失败,请手动复制。"))
                  }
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
          <h4>控件数据</h4>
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
