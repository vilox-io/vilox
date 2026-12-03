import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type CSSProperties,
  type KeyboardEvent,
  type PointerEvent,
  type ReactNode,
} from "react";

export interface SplitPaneProps {
  children: [ReactNode, ReactNode];
  direction?: "horizontal" | "vertical";
  defaultSize?: number;
  min?: number;
  max?: number;
  storageKey?: string;
  className?: string;
}

export function SplitPane({
  children,
  direction = "horizontal",
  defaultSize = 300,
  min = 200,
  max = 640,
  storageKey,
  className = "",
}: SplitPaneProps) {
  const initial = () => {
    if (!storageKey) return defaultSize;
    const saved = Number(localStorage.getItem("vilox.split." + storageKey));
    return Number.isFinite(saved) && saved >= min && saved <= max ? saved : defaultSize;
  };
  const root = useRef<HTMLDivElement>(null);
  const [size, setSize] = useState(initial);
  const [isDragging, setIsDragging] = useState(false);
  const dragging = useRef(false);

  const clamp = useCallback(
    (value: number) => Math.min(max, Math.max(min, value)),
    [max, min],
  );

  useEffect(() => {
    if (!storageKey) return;
    localStorage.setItem("vilox.split." + storageKey, String(size));
  }, [size, storageKey]);

  function position(event: PointerEvent<HTMLDivElement>) {
    const bounds = root.current?.getBoundingClientRect();
    if (!bounds) return;
    const value = direction === "horizontal"
      ? event.clientX - bounds.left
      : event.clientY - bounds.top;
    setSize(clamp(value));
  }

  function keydown(event: KeyboardEvent<HTMLDivElement>) {
    const back = direction === "horizontal" ? "ArrowLeft" : "ArrowUp";
    const forward = direction === "horizontal" ? "ArrowRight" : "ArrowDown";
    if (event.key !== back && event.key !== forward) return;
    event.preventDefault();
    setSize(current => clamp(current + (event.key === forward ? 16 : -16)));
  }

  const style = {
    "--ui-split-size": size + "px",
  } as CSSProperties;

  return (
    <div
      ref={root}
      className={["ui-split", "ui-split--" + direction, className].filter(Boolean).join(" ")}
      style={style}
    >
      <div className="ui-split-pane">{children[0]}</div>
      <div
        className={"ui-split-handle" + (isDragging ? " is-dragging" : "")}
        role="separator"
        aria-orientation={direction === "horizontal" ? "vertical" : "horizontal"}
        aria-valuemin={min}
        aria-valuemax={max}
        aria-valuenow={size}
        tabIndex={0}
        onKeyDown={keydown}
        onDoubleClick={() => setSize(defaultSize)}
        onPointerDown={event => {
          dragging.current = true;
          setIsDragging(true);
          event.currentTarget.setPointerCapture(event.pointerId);
          position(event);
        }}
        onPointerMove={event => {
          if (dragging.current) position(event);
        }}
        onPointerUp={event => {
          dragging.current = false;
          setIsDragging(false);
          event.currentTarget.releasePointerCapture(event.pointerId);
        }}
        onPointerCancel={() => {
          dragging.current = false;
          setIsDragging(false);
        }}
      />
      <div className="ui-split-pane">{children[1]}</div>
    </div>
  );
}
