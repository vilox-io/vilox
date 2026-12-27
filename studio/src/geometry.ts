export function canvasPoint(
  x: number,
  y: number,
  rect: { left: number; top: number; width: number; height: number },
  image: number[],
  input: number[],
): { x: number; y: number } | null {
  if (
    image.length !== 2 || input.length !== 2 ||
    [...image, ...input].some(n => !Number.isSafeInteger(n) || n <= 0) ||
    rect.width <= 0 || rect.height <= 0
  ) return null;

  // object-fit: contain uses the decoded aspect. The encoder may round a
  // short edge, so map each axis to the native grid independently.
  const scale = Math.min(rect.width / image[0], rect.height / image[1]);
  const width = image[0] * scale;
  const height = image[1] * scale;
  const px = x - rect.left - (rect.width - width) / 2;
  const py = y - rect.top - (rect.height - height) / 2;
  if (px < 0 || py < 0 || px >= width || py >= height) return null;
  // Fractional CSS rectangles can put an exact pixel boundary one ULP below it.
  const pixel = (ratio: number, extent: number) =>
    Math.min(extent - 1, Math.floor((ratio + Number.EPSILON) * extent));
  return { x: pixel(px / width, input[0]), y: pixel(py / height, input[1]) };
}
