export interface ModelCallTimingInput {
  startedAt?: string;
  durationMs?: number;
}

export interface ModelCallTimingSummary {
  cumulativeMs: number;
  cumulativeCount: number;
  concurrentMs: number;
  concurrentCount: number;
}

interface TimingSpan {
  start: number;
  end: number;
}

const RFC3339 = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2}):(\d{2})(?:\.(\d{1,9}))?(Z|([+-])(\d{2}):(\d{2}))$/;
const DAYS_IN_MONTH = [31, 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31];

function daysInMonth(year: number, month: number) {
  if (month === 2 && year % 4 === 0 && (year % 100 !== 0 || year % 400 === 0)) return 29;
  return DAYS_IN_MONTH[month - 1];
}

export function parseRFC3339Milliseconds(value?: string): number | undefined {
  if (!value) return undefined;
  const match = RFC3339.exec(value);
  if (!match) return undefined;
  const year = Number(match[1]);
  const month = Number(match[2]);
  const day = Number(match[3]);
  const hour = Number(match[4]);
  const minute = Number(match[5]);
  const second = Number(match[6]);
  if (month < 1 || month > 12 || day < 1 || day > daysInMonth(year, month)) return undefined;
  if (hour > 23 || minute > 59 || second > 59) return undefined;
  let offsetMinutes = 0;
  if (match[8] !== "Z") {
    const offsetHour = Number(match[10]);
    const offsetMinute = Number(match[11]);
    if (offsetHour > 23 || offsetMinute > 59) return undefined;
    offsetMinutes = (match[9] === "-" ? -1 : 1) * (offsetHour * 60 + offsetMinute);
  }
  const date = new Date(0);
  date.setUTCFullYear(year, month - 1, day);
  date.setUTCHours(hour, minute, second, 0);
  const fractionMs = match[7] ? Number(`0.${match[7]}`) * 1000 : 0;
  const milliseconds = date.getTime() - offsetMinutes * 60_000 + fractionMs;
  return Number.isFinite(milliseconds) ? milliseconds : undefined;
}

function validDuration(value: unknown): number | undefined {
  return typeof value === "number" && Number.isFinite(value) && value >= 0 ? value : undefined;
}

function mergeSpans(spans: TimingSpan[]) {
  const sorted = [...spans].sort((left, right) => left.start - right.start || left.end - right.end);
  const merged: TimingSpan[] = [];
  for (const span of sorted) {
    const last = merged[merged.length - 1];
    if (last && span.start <= last.end) {
      if (span.end > last.end) last.end = span.end;
    } else {
      merged.push({ ...span });
    }
  }
  return merged;
}

export function summarizeModelCallTiming(calls: readonly ModelCallTimingInput[]): ModelCallTimingSummary {
  let cumulativeMs = 0;
  let cumulativeCount = 0;
  const spans: TimingSpan[] = [];
  for (const call of calls) {
    const durationMs = validDuration(call.durationMs);
    if (durationMs === undefined) continue;
    cumulativeMs += durationMs;
    cumulativeCount += 1;
    const start = parseRFC3339Milliseconds(call.startedAt);
    if (start === undefined) continue;
    spans.push({ start, end: start + durationMs });
  }
  const concurrentMs = mergeSpans(spans).reduce(
    (total, span) => total + Math.max(0, span.end - span.start),
    0,
  );
  return {
    cumulativeMs: Math.round(cumulativeMs),
    cumulativeCount,
    concurrentMs: Math.round(concurrentMs),
    concurrentCount: spans.length,
  };
}
