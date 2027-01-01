import { useCallback, useEffect, useRef, useState } from "react";

// The document cursor and selection style are shared by all panels.
let activeDrag: (() => void) | null = null;

/* 三栏拖拽体系:左/右栏宽可拖拽 + 记忆 + 左栏图标吸附,全站一套。
   栏宽不是写死的像素,是用户工作台面的一部分——看长设备名就拉宽列表,
   看宽矩阵就收窄详情。拖到阈值以下吸附成纯图标列,是 macOS 侧边栏的
   标准手势,不是额外功能。 */

export interface PanelResizeOptions {
  /** localStorage 持久化键,按页面+侧边唯一。 */
  storageKey: string;
  /** 默认宽度。 */
  defaultWidth: number;
  /** 拖拽允许的最小/最大宽度。 */
  min: number;
  max: number;
  /** 吸附阈值:拖到这个宽度以下时吸附成 collapsedWidth(仅左栏图标列用)。 */
  snapBelow?: number;
  /** 吸附后的宽度(纯图标列)。 */
  collapsedWidth?: number;
  /** 栏在左还是右:右栏往左拖变宽,符号相反。默认 left。 */
  side?: "left" | "right";
}

export interface PanelResize {
  width: number;
  collapsed: boolean;
  /** 绑到拖柄上的 props。 */
  handleProps: {
    onPointerDown: (event: React.PointerEvent<HTMLDivElement>) => void;
    role: "separator";
    "aria-orientation": "vertical";
  };
  dragging: boolean;
}

export function usePanelResize(options: PanelResizeOptions): PanelResize {
  const { storageKey, defaultWidth, min, max, snapBelow, collapsedWidth, side = "left" } = options;

  const readInitial = (): { width: number; collapsed: boolean } => {
    try {
      const raw = localStorage.getItem(storageKey);
      if (!raw) return { width: defaultWidth, collapsed: false };
      const parsed = JSON.parse(raw) as { width?: number; collapsed?: boolean };
      return {
        width: typeof parsed.width === "number" ? parsed.width : defaultWidth,
        collapsed: parsed.collapsed === true,
      };
    } catch {
      return { width: defaultWidth, collapsed: false };
    }
  };

  const [state, setState] = useState(readInitial);
  const [dragging, setDragging] = useState(false);
  const stateRef = useRef(state);
  const dragRef = useRef<(() => void) | null>(null);
  stateRef.current = state;

  useEffect(() => {
    try {
      localStorage.setItem(storageKey, JSON.stringify({ width: state.width, collapsed: state.collapsed }));
    } catch {
      /* localStorage 不可用时静默,宽度仍可在本次会话内拖拽。 */
    }
  }, [storageKey, state]);

  useEffect(() => () => {
    dragRef.current?.();
  }, []);

  const onPointerDown = useCallback(
    (downEvent: React.PointerEvent<HTMLDivElement>) => {
      if (activeDrag) return;
      downEvent.preventDefault();
      const target = downEvent.currentTarget;
      const pointerId = downEvent.pointerId;
      const startX = downEvent.clientX;
      const { width, collapsed } = stateRef.current;
      const startWidth = collapsed ? collapsedWidth ?? width : width;
      const previousCursor = document.body.style.cursor;
      const previousUserSelect = document.body.style.userSelect;
      const controller = new AbortController();

      function stop() {
        if (activeDrag !== stop) return;
        dragRef.current = null;
        activeDrag = null;
        controller.abort();
        if (target.hasPointerCapture(pointerId)) target.releasePointerCapture(pointerId);
        document.body.style.cursor = previousCursor;
        document.body.style.userSelect = previousUserSelect;
        setDragging(false);
      }

      const onMove = (moveEvent: PointerEvent) => {
        if (moveEvent.pointerId !== pointerId) return;
        const raw = moveEvent.clientX - startX;
        const delta = side === "right" ? -raw : raw;
        const width = startWidth + delta;
        if (snapBelow != null && collapsedWidth != null && width < snapBelow) {
          setState({ width: Math.round(collapsedWidth), collapsed: true });
        } else {
          setState({ width: Math.round(Math.min(max, Math.max(min, width))), collapsed: false });
        }
      };

      const onPointerEnd = (event: PointerEvent) => {
        if (event.pointerId === pointerId) stop();
      };

      target.setPointerCapture(pointerId);
      window.addEventListener("pointermove", onMove, { signal: controller.signal });
      window.addEventListener("pointerup", onPointerEnd, { signal: controller.signal });
      window.addEventListener("pointercancel", onPointerEnd, { signal: controller.signal });
      window.addEventListener("blur", stop, { signal: controller.signal });
      target.addEventListener("lostpointercapture", onPointerEnd, { signal: controller.signal });
      dragRef.current = stop;
      activeDrag = stop;
      setDragging(true);
      document.body.style.cursor = "col-resize";
      document.body.style.userSelect = "none";
    },
    [min, max, snapBelow, collapsedWidth, side],
  );

  return {
    width: state.width,
    collapsed: state.collapsed,
    dragging,
    handleProps: {
      onPointerDown,
      role: "separator",
      "aria-orientation": "vertical",
    },
  };
}

export function ResizeHandle({ handleProps, dragging }: { handleProps: PanelResize["handleProps"]; dragging: boolean }) {
  return (
    <div
      {...handleProps}
      className={"resize-handle" + (dragging ? " is-dragging" : "")}
      aria-label="拖拽调整宽度"
    />
  );
}
