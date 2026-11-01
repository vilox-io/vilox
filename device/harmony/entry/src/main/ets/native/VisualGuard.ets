export interface VisualGuardValue { bounds: Array<number>; }

// Physical pixel edges are exclusive on the right/bottom; never clip them.
export function visualGuardBounds(operation: string, selector: boolean, guard: VisualGuardValue | undefined,
  x: number | undefined, y: number | undefined, width: number, height: number): Array<number> | undefined {
  if (guard === undefined) { return undefined; }
  if (!['tap', 'longPress', 'doubleTap'].includes(operation) || selector || !guard || Object.keys(guard).length !== 1 || !Array.isArray(guard.bounds) || guard.bounds.length !== 4 ||
      !guard.bounds.every((value: number) => Number.isInteger(value) && value >= 0) || x === undefined || y === undefined || !Number.isFinite(x) || !Number.isFinite(y)) { throw new Error('visual guard invalid'); }
  const bounds = guard.bounds;
  if (bounds[0] >= bounds[2] || bounds[1] >= bounds[3] || bounds[2] > width || bounds[3] > height ||
      x < bounds[0] || x >= bounds[2] || y < bounds[1] || y >= bounds[3] ||
      bounds[2] - bounds[0] > (4 * 1024 * 1024) / (bounds[3] - bounds[1])) { throw new Error('visual guard region outside budget or capture'); }
  return bounds;
}
