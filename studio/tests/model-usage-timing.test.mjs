import assert from "node:assert/strict";
import test from "node:test";

import {
  parseRFC3339Milliseconds,
  summarizeModelCallTiming,
} from "../src/features/home/model-usage-timing.ts";

function at(offsetMs) {
  return new Date(Date.UTC(2026, 0, 1, 0, 0, 0, offsetMs)).toISOString();
}

test("counts overlapping model calls once in concurrent wall time", () => {
  const summary = summarizeModelCallTiming([
    { startedAt: at(0), durationMs: 100 },
    { startedAt: at(50), durationMs: 100 },
  ]);
  assert.equal(summary.cumulativeMs, 200);
  assert.equal(summary.cumulativeCount, 2);
  assert.equal(summary.concurrentMs, 150);
  assert.equal(summary.concurrentCount, 2);
});

test("nested intervals do not extend concurrent wall time", () => {
  const summary = summarizeModelCallTiming([
    { startedAt: at(0), durationMs: 100 },
    { startedAt: at(20), durationMs: 10 },
  ]);
  assert.equal(summary.cumulativeMs, 110);
  assert.equal(summary.concurrentMs, 100);
});

test("adjacent intervals share an endpoint without a gap", () => {
  const summary = summarizeModelCallTiming([
    { startedAt: at(0), durationMs: 10 },
    { startedAt: at(10), durationMs: 5 },
    { startedAt: at(30), durationMs: 1 },
  ]);
  assert.equal(summary.cumulativeMs, 16);
  assert.equal(summary.concurrentMs, 16);
});

test("invalid timestamps and durations are excluded from their measures", () => {
  const summary = summarizeModelCallTiming([
    { startedAt: at(0), durationMs: 50 },
    { startedAt: "2026-02-30T00:00:00Z", durationMs: 50 },
    { startedAt: "", durationMs: 25 },
    { startedAt: at(25), durationMs: -1 },
    { startedAt: at(25), durationMs: Number.NaN },
    { startedAt: "2026-01-01T08:00:00.025+08:00", durationMs: 25 },
  ]);
  assert.equal(summary.cumulativeMs, 150);
  assert.equal(summary.cumulativeCount, 4);
  assert.equal(summary.concurrentMs, 50);
  assert.equal(summary.concurrentCount, 2);
});

test("parses RFC3339 timestamps with offsets and millisecond precision", () => {
  assert.equal(
    parseRFC3339Milliseconds("2026-01-01T08:00:00.025+08:00"),
    parseRFC3339Milliseconds("2026-01-01T00:00:00.025Z"),
  );
  assert.equal(parseRFC3339Milliseconds("2026-01-01T00:00:00Z"), Date.UTC(2026, 0, 1));
  assert.equal(parseRFC3339Milliseconds("2026-01-01T00:00:00.000Z"), Date.UTC(2026, 0, 1));
  assert.equal(parseRFC3339Milliseconds("2026-01-01T00:00:00.001Z"), Date.UTC(2026, 0, 1) + 1);
  assert.equal(parseRFC3339Milliseconds("not-a-time"), undefined);
  assert.equal(parseRFC3339Milliseconds("2026-02-30T00:00:00Z"), undefined);
  assert.equal(parseRFC3339Milliseconds("2026-01-01T00:00:00+24:00"), undefined);
});
