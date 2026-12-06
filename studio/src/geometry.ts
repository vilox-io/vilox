export function canvasPoint(
  x: number,
  y: number,
  rect: { left: number; top: number; width: number; height: number },
  size: number[],
): { x: number; y: number } | null {
  if (
    size.length !== 2 ||
    size.some((n) => !Number.isFinite(n) || n <= 0) ||
    rect.width <= 0 ||
    rect.height <= 0
  )
    return null;
  const scale = Math.min(rect.width / size[0], rect.height / size[1]);
  const left = rect.left + (rect.width - size[0] * scale) / 2;
  const top = rect.top + (rect.height - size[1] * scale) / 2;
  const px = (x - left) / scale,
    py = (y - top) / scale;
  if (px < 0 || py < 0 || px >= size[0] || py >= size[1]) return null;
  return { x: Math.floor(px), y: Math.floor(py) };
}
