import { useEffect, useRef, useState, type MouseEvent } from "react";
import { boundsOf, nodeLabel, selectorForNode, type ObservedNode } from "./tree";

export function DeviceShot({
  screenshot,
  appId,
  nodes,
  onTap,
  onPick,
}: {
  screenshot: string;
  appId?: string;
  nodes?: ObservedNode[];
  onTap?: (point: { x: number; y: number }) => void;
  onPick?: (node: ObservedNode) => void;
}) {
  const [size, setSize] = useState<[number, number] | null>(null);
  const image = useRef<HTMLImageElement>(null);
  const [selected, setSelected] = useState("");

  useEffect(() => {
    const element = image.current;
    if (!element) return;
    const update = () => setSize([element.naturalWidth, element.naturalHeight]);
    if (element.complete) update();
    element.addEventListener("load", update);
    return () => element.removeEventListener("load", update);
  }, [screenshot]);

  function tap(event: MouseEvent<HTMLDivElement>) {
    const node = image.current;
    if (!onTap || !size || !node) return;
    const rect = node.getBoundingClientRect();
    const scale = Math.min(rect.width / size[0], rect.height / size[1]);
    const left = (rect.width - size[0] * scale) / 2;
    const top = (rect.height - size[1] * scale) / 2;
    const x = Math.floor((event.clientX - rect.left - left) / scale);
    const y = Math.floor((event.clientY - rect.top - top) / scale);
    if (x < 0 || y < 0 || x >= size[0] || y >= size[1]) return;
    onTap({ x, y });
  }

  return (
    <div className="case-device-shot">
      <div
        className={"case-device-frame" + (onTap ? " is-tappable" : "")}
        style={{
          aspectRatio: size ? `${size[0]} / ${size[1]}` : "9 / 19.5",
          width: size ? `min(100%, calc(54vh * ${size[0] / size[1]}))` : "min(100%, 240px)",
        }}
        onClick={tap}
        role={onTap ? "button" : undefined}
        tabIndex={onTap ? 0 : undefined}
        onKeyDown={onTap ? event => {
          if (!size || (event.key !== "Enter" && event.key !== " ")) return;
          event.preventDefault();
          onTap({ x: Math.floor(size[0] / 2), y: Math.floor(size[1] / 2) });
        } : undefined}
      >
        <img
          ref={image}
          src={screenshot.startsWith("data:") ? screenshot : "data:image/jpeg;base64," + screenshot}
          alt="设备画面"
          draggable={false}
        />
        {size && nodes?.map((node, index) => {
          const bounds = boundsOf(node);
          const selector = selectorForNode(node);
          if (!bounds || !selector) return null;
          const [left, top, right, bottom] = bounds;
          const id = `${index}:${nodeLabel(node)}`;
          return (
            <button
              key={id}
              type="button"
              className={"case-node-box" + (selected === id ? " is-selected" : "")}
              style={{
                left: `${(left / size[0]) * 100}%`,
                top: `${(top / size[1]) * 100}%`,
                width: `${((right - left) / size[0]) * 100}%`,
                height: `${((bottom - top) / size[1]) * 100}%`,
              }}
              aria-label={`选择 ${nodeLabel(node) || "元素"}`}
              title={nodeLabel(node)}
              onClick={event => {
                event.stopPropagation();
                setSelected(id);
                onPick?.(node);
              }}
            />
          );
        })}
      </div>
      <div className="case-device-caption">
        <span>{appId || "设备画面"}</span>
        {size && <span>{size[0]} × {size[1]}</span>}
      </div>
    </div>
  );
}
