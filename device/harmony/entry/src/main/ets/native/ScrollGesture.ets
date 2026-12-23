import { UINode } from '../protocol/Generated';

export interface ScrollGesture {
  from: Array<number>;
  to: Array<number>;
  failure: string;
}

// Driver.swipe is one finger path. A visible editor anywhere on that path
// receives the gesture, so the named container does not scroll. A gap between
// stacked editors is only empty on the current frame. Use a column that no
// overlapping editor occupies for the whole span, or refuse before injection.
const scrollPathBlocked: string = 'INPUT_GEOMETRY_UNAVAILABLE';
const minimumClearColumn: number = 24;

function refused(code: string): ScrollGesture {
  return { from: [], to: [], failure: code };
}

function editableRects(region: UINode): Array<Array<number>> {
  const rects: Array<Array<number>> = [];
  const visit = (child: UINode): void => {
    if (child.visible === true && child.editable === true) { rects.push(child.bounds); }
    const children = child.children;
    if (children !== undefined) {
      for (const grandchild of children) { visit(grandchild); }
    }
  };
  const children = region.children;
  if (children !== undefined) {
    for (const child of children) { visit(child); }
  }
  return rects;
}

function segmentCrosses(rect: Array<number>, from: Array<number>, to: Array<number>): boolean {
  if (rect.length !== 4 || rect[2] <= rect[0] || rect[3] <= rect[1]) { return false; }
  const sameX = from[0] === to[0];
  const sameY = from[1] === to[1];
  if (!sameX && !sameY) { return true; }
  if (sameX && !(rect[0] <= from[0] && from[0] < rect[2])) { return false; }
  if (!sameX && !(rect[1] <= from[1] && from[1] < rect[3])) { return false; }
  const lo = sameX ? Math.min(from[1], to[1]) : Math.min(from[0], to[0]);
  const hi = sameX ? Math.max(from[1], to[1]) : Math.max(from[0], to[0]);
  const start = sameX ? rect[1] : rect[0];
  const end = sameX ? rect[3] : rect[2];
  return lo < end && hi >= start;
}

export function scrollGestureCrossesEditable(region: UINode, from: Array<number>, to: Array<number>): boolean {
  for (const rect of editableRects(region)) {
    if (segmentCrosses(rect, from, to)) { return true; }
  }
  return false;
}

function mergeIntervals(intervals: Array<Array<number>>): Array<Array<number>> {
  const ordered = intervals.slice().sort((left: Array<number>, right: Array<number>): number => left[0] - right[0]);
  const merged: Array<Array<number>> = [];
  for (const interval of ordered) {
    if (interval[1] <= interval[0]) { continue; }
    const last = merged.length === 0 ? undefined : merged[merged.length - 1];
    if (last !== undefined && interval[0] <= last[1]) { last[1] = Math.max(last[1], interval[1]); }
    else { merged.push([interval[0], interval[1]]); }
  }
  return merged;
}

function blockedColumns(rects: Array<Array<number>>, box: Array<number>, top: number, bottom: number): Array<Array<number>> {
  const intervals: Array<Array<number>> = [];
  const lo = Math.min(top, bottom);
  const hi = Math.max(top, bottom);
  for (const rect of rects) {
    if (rect.length !== 4 || rect[2] <= rect[0] || rect[3] <= rect[1]) { continue; }
    if (!(lo < rect[3] && hi >= rect[1])) { continue; }
    const left = Math.max(rect[0], box[0]);
    const right = Math.min(rect[2], box[2]);
    if (right > left) { intervals.push([left, right]); }
  }
  return mergeIntervals(intervals);
}

function openColumns(boxLeft: number, boxRight: number, blocked: Array<Array<number>>): Array<Array<number>> {
  const gaps: Array<Array<number>> = [];
  let cursor = boxLeft;
  for (const interval of blocked) {
    const start = Math.max(interval[0], boxLeft);
    const end = Math.min(interval[1], boxRight);
    if (end <= cursor) { continue; }
    if (start > cursor) { gaps.push([cursor, start]); }
    cursor = end;
  }
  if (cursor < boxRight) { gaps.push([cursor, boxRight]); }
  return gaps;
}

function columnX(gap: Array<number>): number {
  return gap[0] + Math.floor((gap[1] - gap[0]) / 2);
}

function chooseColumn(gaps: Array<Array<number>>, center: number): number | undefined {
  let selected: Array<number> | undefined = undefined;
  let selectedWidth = -1;
  let selectedDistance = 0;
  for (const gap of gaps) {
    const width = gap[1] - gap[0];
    if (width < minimumClearColumn) { continue; }
    const distance = Math.abs(columnX(gap) - center);
    const nearer = selected !== undefined && width === selectedWidth &&
      (distance < selectedDistance || (distance === selectedDistance && gap[0] < selected[0]));
    if (selected === undefined || width > selectedWidth || nearer) {
      selected = gap;
      selectedWidth = width;
      selectedDistance = distance;
    }
  }
  if (selected === undefined) { return undefined; }
  return columnX(selected);
}

export function planScrollGesture(region: UINode, box: Array<number>, direction: string): ScrollGesture {
  const x = Math.floor((box[0] + box[2]) / 2);
  const y = Math.floor((box[1] + box[3]) / 2);
  const left = Math.floor(box[0] + (box[2] - box[0]) / 5);
  const right = Math.floor(box[2] - (box[2] - box[0]) / 5);
  const top = Math.floor(box[1] + (box[3] - box[1]) / 5);
  const bottom = Math.floor(box[3] - (box[3] - box[1]) / 5);
  if (direction === 'left') { return { from: [right, y], to: [left, y], failure: '' }; }
  if (direction === 'right') { return { from: [left, y], to: [right, y], failure: '' }; }
  if (direction !== 'up' && direction !== 'down') { return refused('INVALID_REQUEST'); }
  const fromY = direction === 'up' ? bottom : top;
  const toY = direction === 'up' ? top : bottom;
  const center: ScrollGesture = { from: [x, fromY], to: [x, toY], failure: '' };
  if (!scrollGestureCrossesEditable(region, center.from, center.to)) { return center; }
  const column = chooseColumn(openColumns(box[0], box[2], blockedColumns(editableRects(region), box, fromY, toY)), x);
  if (column === undefined) { return refused(scrollPathBlocked); }
  const lateral: ScrollGesture = { from: [column, fromY], to: [column, toY], failure: '' };
  if (scrollGestureCrossesEditable(region, lateral.from, lateral.to)) { return refused(scrollPathBlocked); }
  return lateral;
}
