import { canvasPoint } from "./geometry";

export type CanvasSurface = {
  sessionKey: string;
  observationId: string;
  viewport: string;
  physicalSize: readonly number[];
  image: string;
  element: object;
  rect: { left: number; top: number; width: number; height: number };
};
export type CanvasPointer = {
  pointerId: number;
  pointerType: string;
  isPrimary: boolean;
  button: number;
  buttons: number;
  clientX: number;
  clientY: number;
  timeStamp: number;
};
export type CanvasCancellation = "pointer" | "surface" | "outside" | "clock" | "duration" | "returned";
export type CanvasCompletion =
  | { operation: "tap"; params: { x: number; y: number } }
  | { operation: "swipe"; params: { from: number[]; to: number[]; durationMs: number } }
  | { cancelled: CanvasCancellation };

function validSurface(surface: CanvasSurface) {
  return !!surface.sessionKey && !!surface.observationId && !!surface.viewport && !!surface.image &&
    surface.physicalSize.length === 2 && surface.physicalSize.every(value => Number.isSafeInteger(value) && value > 0) &&
    Object.values(surface.rect).every(Number.isFinite) && surface.rect.width > 0 && surface.rect.height > 0;
}
function sameSurface(left: CanvasSurface, right: CanvasSurface) {
  return validSurface(right) && left.sessionKey === right.sessionKey && left.observationId === right.observationId &&
    left.viewport === right.viewport && left.image === right.image && left.element === right.element &&
    left.physicalSize.every((value, index) => value === right.physicalSize[index]) &&
    left.rect.left === right.rect.left && left.rect.top === right.rect.top &&
    left.rect.width === right.rect.width && left.rect.height === right.rect.height;
}
function point(surface: CanvasSurface, pointer: CanvasPointer) {
  if (!Number.isFinite(pointer.clientX) || !Number.isFinite(pointer.clientY)) return null;
  return canvasPoint(pointer.clientX, pointer.clientY, surface.rect, [...surface.physicalSize]);
}

// This only recognizes one complete gesture. Native dispatch and recording
// remain with DeviceCard's existing manual.input owner.
export function createCanvasGesture() {
  let active: {
    surface: CanvasSurface;
    down: CanvasPointer;
    from: { x: number; y: number };
    maxDistance: number;
    lastTime: number;
  } | undefined;
  function cancel() { active = undefined; }
  function begin(surface: CanvasSurface, pointer: CanvasPointer) {
    if (active) { cancel(); return false; }
    if (!validSurface(surface) || !pointer.isPrimary || pointer.button !== 0 || pointer.buttons !== 1 ||
        !Number.isInteger(pointer.pointerId) || !["mouse", "touch", "pen"].includes(pointer.pointerType) ||
        !Number.isFinite(pointer.timeStamp)) return false;
    const from = point(surface, pointer);
    if (!from) return false;
    active = { surface: { ...surface, rect: { ...surface.rect }, physicalSize: [...surface.physicalSize] },
      down: { ...pointer }, from, maxDistance: 0, lastTime: pointer.timeStamp };
    return true;
  }
  function update(surface: CanvasSurface | null, pointer: CanvasPointer, ending: boolean): CanvasCancellation | null {
    if (!active) return null;
    let rejected: CanvasCancellation | null = null;
    if (!surface || !sameSurface(active.surface, surface)) rejected = "surface";
    else if (pointer.pointerId !== active.down.pointerId || pointer.pointerType !== active.down.pointerType ||
        !pointer.isPrimary || (ending ? pointer.button !== 0 || pointer.buttons !== 0 : pointer.buttons !== 1)) rejected = "pointer";
    else if (!Number.isFinite(pointer.timeStamp) || pointer.timeStamp < active.lastTime) rejected = "clock";
    else if (!point(surface, pointer)) rejected = "outside";
    if (rejected) { cancel(); return rejected; }
    active.maxDistance = Math.max(active.maxDistance,
      Math.hypot(pointer.clientX - active.down.clientX, pointer.clientY - active.down.clientY));
    active.lastTime = pointer.timeStamp;
    return null;
  }
  function move(surface: CanvasSurface | null, pointer: CanvasPointer) { return update(surface, pointer, false); }
  function finish(surface: CanvasSurface | null, pointer: CanvasPointer): CanvasCompletion | null {
    if (!active) return null;
    const rejected = update(surface, pointer, true);
    if (rejected) return { cancelled: rejected };
    const gesture = active!;
    cancel();
    const to = point(gesture.surface, pointer)!;
    if (gesture.maxDistance < 6) return { operation: "tap", params: to };
    if (to.x === gesture.from.x && to.y === gesture.from.y) return { cancelled: "returned" };
    const durationMs = Math.round(pointer.timeStamp - gesture.down.timeStamp);
    if (durationMs < 100 || durationMs > 3000) return { cancelled: "duration" };
    return { operation: "swipe", params: { from: [gesture.from.x, gesture.from.y], to: [to.x, to.y], durationMs } };
  }
  return { begin, move, finish, cancel, active: () => !!active };
}
