import { useCallback, useEffect, useRef, useState } from "react";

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
    onPointerDown: (event: React.PointerEvent) => void;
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
  stateRef.current = state;

  useEffect(() => {
    try {
      localStorage.setItem(storageKey, JSON.stringify({ width: state.width, collapsed: state.collapsed }));
    } catch {
      /* localStorage 不可用时静默,宽度仍可在本次会话内拖拽。 */
    }
  }, [storageKey, state]);

  const onPointerDown = useCallback(
    (downEvent: React.PointerEvent) => {
      downEvent.preventDefault();
      const startX = downEvent.clientX;
      const startWidth = stateRef.current.width;
      const startCollapsed = stateRef.current.collapsed;
      setDragging(true);
      document.body.style.cursor = "col-resize";
      document.body.style.userSelect = "none";

      const onMove = (moveEvent: PointerEvent) => {
        const raw = moveEvent.clientX - startX;
        const delta = side === "right" ? -raw : raw;
        setState(() => {
          // 从左栏吸附态拖出:一旦超过吸附宽就先还原成默认最小可拖宽度。
          const base = startCollapsed ? collapsedWidth ?? startWidth : startWidth;
          let next = base + delta;
          let collapsed = false;
          if (snapBelow != null && collapsedWidth != null) {
            if (next < snapBelow) {
              collapsed = true;
              next = collapsedWidth;
            } else {
              next = Math.min(max, Math.max(min, next));
            }
          } else {
            next = Math.min(max, Math.max(min, next));
          }
          return { width: Math.round(next), collapsed };
        });
      };

      const onUp = () => {
        setDragging(false);
        document.body.style.cursor = "";
        document.body.style.userSelect = "";
        window.removeEventListener("pointermove", onMove);
        window.removeEventListener("pointerup", onUp);
      };

      window.addEventListener("pointermove", onMove);
      window.addEventListener("pointerup", onUp);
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
