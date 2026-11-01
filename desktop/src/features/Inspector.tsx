import { useState } from "react";
import type { Observation, UINode } from "../generated/protocol";
import { nativeNodes } from "../native-selection";
import { inspectableBounds, selectorSuggestions } from "../inspector";

export function InspectorOverlay({ observation, selected, choose }: {
  observation: Observation; selected?: string; choose: (nodeId: string) => void;
}) {
  const [hovered, setHovered] = useState("");
  const size = observation.viewport.physicalSize;
  if (!Array.isArray(size) || size.length !== 2 || size.some(value => typeof value !== "number" || !Number.isFinite(value) || value <= 0)) return null;
  return <svg className="inspector-overlay" data-testid="inspector-overlay" viewBox={`0 0 ${size[0]} ${size[1]}`}
    preserveAspectRatio="xMidYMid meet" role="group" aria-label="当前采集画面的元素框">
    {nativeNodes(observation.tree ?? []).filter(inspectableBounds).map((node, index) => <rect key={node.nodeId + ":" + index}
      data-node-id={node.nodeId} x={node.bounds[0]} y={node.bounds[1]} width={node.bounds[2] - node.bounds[0]} height={node.bounds[3] - node.bounds[1]}
      className={selected === node.nodeId ? "selected" : hovered === node.nodeId ? "hovered" : ""}
      tabIndex={0} role="button" aria-label={node.id || node.label || node.class || node.nodeId}
      onPointerEnter={() => setHovered(node.nodeId)} onPointerLeave={() => setHovered("")}
      onPointerDown={event => event.stopPropagation()} onClick={event => { event.stopPropagation(); choose(node.nodeId); }}
      onKeyDown={event => { if (event.key === "Enter" || event.key === " ") { event.preventDefault(); event.stopPropagation(); choose(node.nodeId); } }}>
      <title>{node.id || node.label || node.class || node.nodeId}</title>
    </rect>)}
  </svg>;
}

export function InspectorSelection({ observation, selected }: { observation: Observation; selected: UINode | null }) {
  const [notice, setNotice] = useState("");
  if (!selected) return <p className="muted">悬停查看元素范围，点击元素框或元素树查看定位建议；选择元素不会输入设备。</p>;
  const suggestions = selectorSuggestions(observation, selected);
  return <section className="inspector-selection" data-testid="inspector-selection">
    <h3>选中元素 · {selected.id || selected.class || selected.nodeId}</h3>
    <dl><dt>采集来源</dt><dd>{observation.appContext} · #{observation.captureSeq}</dd>
      <dt>范围</dt><dd>{selected.bounds.join(", ")}</dd><dt>节点句柄</dt><dd><code>{selected.nodeId}</code>（仅当前采集）</dd></dl>
    {selected.inputProtection === "protected" && <p>受保护控件：不以其文本生成定位或断言。</p>}
    {!observation.treeComplete && <p className="warning-text">元素树不完整，无法证明选择器唯一性。</p>}
    {!suggestions.length && <p>没有可证明的可移植字段；不会把当前节点句柄或坐标复制成回放定位。</p>}
    {suggestions.map(suggestion => <div className="selector-suggestion" key={suggestion.source}>
      <code>{suggestion.source}</code>
      <span data-testid="selector-certainty" className={suggestion.unique ? "success-text" : "warning-text"}>
        {suggestion.unique ? "当前完整树内唯一" : `${suggestion.count} 个已知匹配${suggestion.unknown ? ` · ${suggestion.unknown} 个事实未知` : ""} · 唯一性未证明`}
      </span>
      <button type="button" disabled={!suggestion.unique} onClick={() => {
        setNotice("");
        void navigator.clipboard.writeText(suggestion.source).then(() => setNotice("已复制 TypeScript 定位。"), () => setNotice("剪贴板写入失败，请手动复制以上定位。"));
      }}>复制 TypeScript</button>
    </div>)}
    {notice && <p role="status">{notice}</p>}
    <details><summary>元素事实</summary><pre>{JSON.stringify(selected, (_key, value) => _key === "children" ? undefined : value, 2)}</pre></details>
  </section>;
}
