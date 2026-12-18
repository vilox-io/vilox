import assert from "node:assert/strict";
import test from "node:test";

import {
  buildExplorationDraftRequest,
  explorationDraftUsesVision,
  parseExplorationDraft,
} from "../src/features/home/exploration-draft.ts";

function provenance(checks = []) {
  return {
    sessionId: "session-1",
    actions: [{
      step: 0,
      operation: "tap",
      callId: "call-1",
      observationId: "obs-before",
      nodeRef: 3,
    }],
    observations: [{
      observationId: "obs-after",
      method: "device.observe",
      evidenceRefs: ["ev-shot", "ev-tree"],
    }],
    checks,
  };
}

test("parses draft provenance without copying raw evidence", () => {
  const parsed = parseExplorationDraft({
    source: "test('draft', async context => {});",
    verified: false,
    checkCount: 2,
    provenance: provenance([
      {
        step: 1,
        obligationId: "check1",
        condition: "text",
        observationId: "obs-after",
        nodeRef: 4,
        authorSource: "author",
        evidenceRefs: ["ev-shot", "ev-tree"],
      },
      {
        step: 2,
        obligationId: "check2",
        condition: "visual",
        observationId: "obs-after",
        authorSource: "author",
        evidenceRefs: ["ev-shot"],
      },
    ]),
  });
  assert.equal(parsed.verified, false);
  assert.equal(parsed.provenance.sessionId, "session-1");
  assert.equal(parsed.provenance.checks[1].obligationId, "check2");
  assert.equal(parsed.provenance.checks[1].condition, "visual");
  assert.equal(parsed.provenance.actions[0].callId, "call-1");
  assert.equal(explorationDraftUsesVision(parsed), true);
});

test("rejects missing or inconsistent provenance and visual node targets", () => {
  const base = {
    source: "test('draft', async context => {});",
    verified: false,
    checkCount: 1,
    provenance: provenance([{
      step: 1,
      obligationId: "check1",
      condition: "visual",
      observationId: "obs-after",
      authorSource: "author",
      evidenceRefs: ["ev-shot"],
    }]),
  };
  assert.throws(() => parseExplorationDraft({ ...base, provenance: undefined }), /动作草稿结果格式无效/);
  assert.throws(() => parseExplorationDraft({ ...base, checkCount: 2 }), /动作草稿来源格式无效/);
  assert.throws(() => parseExplorationDraft({
    ...base,
    provenance: provenance([{ ...base.provenance.checks[0], nodeRef: 4 }]),
  }), /动作草稿来源格式无效/);
  assert.throws(() => parseExplorationDraft({
    ...base,
    provenance: provenance([{ ...base.provenance.checks[0], authorSource: "model" }]),
  }), /动作草稿来源格式无效/);
});

test("builds explicit author checks without leaking visual checks into node targets", () => {
  const observations = [{
    observationId: "obs",
    nodes: [
      { ref: 1, editable: false },
      { ref: 2, editable: true },
      { ref: 3, checked: false },
    ],
  }];
  const built = buildExplorationDraftRequest(
    observations,
    {
      obs: {
        1: { selected: true, expected: "Total" },
        2: { selected: true, expected: "42" },
        3: { selected: true, expectedChecked: false },
      },
    },
    { obs: [{ id: "visual-1", expectation: "  视频正在播放且进度在推进  " }] },
    { obs: "./steps/local" },
  );
  assert.equal(built.hasUnfilledCheck, false);
  assert.deepEqual(built.checks, [
    { observationId: "obs", nodeRef: 1, condition: "text", expected: "Total" },
    { observationId: "obs", nodeRef: 2, condition: "inputValue", expected: "42" },
    { observationId: "obs", nodeRef: 3, condition: "checked", expected: false },
    { observationId: "obs", condition: "visual", expected: "视频正在播放且进度在推进" },
  ]);
  assert.equal("nodeRef" in built.checks.at(-1), false);
  assert.deepEqual(built.localSteps, [{ observationId: "obs", module: "./steps/local" }]);
});

test("an empty selected or visual expectation stays unfilled", () => {
  const observations = [{ observationId: "obs", nodes: [{ ref: 1 }] }];
  const built = buildExplorationDraftRequest(
    observations,
    { obs: { 1: { selected: true } } },
    { obs: [{ id: "visual-1", expectation: "  " }] },
    {},
  );
  assert.equal(built.hasUnfilledCheck, true);
  assert.deepEqual(built.checks, []);
});
