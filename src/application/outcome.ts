import { z } from 'zod';
import { Identity, sameCheckInstance, checkHasUncertainty, checkWasExecuted } from '@vela/wright';
import { CommandProjectionInput, CommandOutcome, RunOutcomeFacts, type CommandOutcome as Outcome, type RunOutcomeFacts as Facts } from './contracts.js';

const projectionEnvelope = CommandProjectionInput.omit({ result: true }).extend({ result: z.unknown().optional() });
const statusByCode = { 0: 'passed', 1: 'failed', 2: 'blocked', 3: 'uncertain', 4: 'cancelled', 64: 'not_evaluated', 69: 'not_evaluated', 70: 'not_evaluated', 77: 'not_evaluated' } as const;

/** The sole pure internal product exit-code projection over trusted Coordinator facts.
 * No IO; accepted/query success is never test pass.
 * Parsing/JSON flags cannot establish provenance. Future Control integration MUST
 * reconstruct the graph from frozen SQLite/ledger + trusted adapter facts, never pass
 * arbitrary worker/CLI/MCP reports into this trusted slot. Supplied sets are compared
 * here; their independent database derivation is not implemented by this function.
 */
export function projectCommandOutcome(input: unknown): Outcome {
  const envelope = projectionEnvelope.safeParse(input);
  if (!envelope.success) return CommandOutcome.parse({ schemaVersion: 2, cliContractVersion: 2, commandStatus: 'failed', exitCode: 64, businessStatus: 'not_evaluated', projectionIssues: envelope.error.issues.map(i => i.message) });
  const command = envelope.data;
  const output: Outcome = {
    schemaVersion: 2, cliContractVersion: 2, commandStatus: 'completed', exitCode: 0, businessStatus: 'not_evaluated', projectionIssues: [],
    ...(command.requestId ? { requestId: command.requestId } : {}), ...(command.runId ? { runId: command.runId } : {}),
    ...(command.error ? { error: command.error } : {}), ...(command.queryResult !== undefined ? { queryResult: command.queryResult } : {}),
  };
  let facts: Facts | undefined;
  if (command.result !== undefined) {
    const raw = z.json().safeParse(command.result);
    if (raw.success) output.rawResult = raw.data;
    const parsed = RunOutcomeFacts.safeParse(command.result);
    if (parsed.success) { facts = parsed.data; output.result = facts; }
    else output.projectionIssues.push(...parsed.error.issues.map(i => i.message));
  }
  const finish = (code: Outcome['exitCode'], businessStatus: Outcome['businessStatus'] = statusByCode[code]) => {
    output.exitCode = code; output.businessStatus = businessStatus;
    output.commandStatus = code === 0 ? 'completed' : 'failed';
    return CommandOutcome.parse(output);
  };
  // Preserve independently typed uncertainty even when unrelated fields/claimed passes are corrupt.
  // No inferred missing facts on this path: absence alone cannot turn an invalid report into uncertainty.
  const rawFacts = record(command.result);
  const unsettled = knownUncertainty(command.result);
  if (command.error) {
    if (command.error.dispatchState === 'unknown' || unsettled || facts && hasUncertainty(facts)) return finish(3);
    return finish(({ invalid_input: 64, service_unavailable: 69, forbidden: 77, internal_error: 70 } as const)[command.error.category]);
  }
  if (command.commandKind === 'accepted') {
    if (!command.runId) { output.projectionIssues.push('Accepted command requires a durably accepted runId'); return finish(70); }
    output.commandStatus = 'accepted';
    return CommandOutcome.parse(output);
  }
  if (command.commandKind === 'query' || command.commandKind === 'completed') return finish(0, 'not_evaluated');
  // Waiting commands use exactly: 3 -> 4 -> 70 -> 1 -> 2 -> 0.
  if (unsettled || facts && hasUncertainty(facts)) return finish(3);
  if (rawFacts.cancelConfirmed === true && rawFacts.cancelRequested === true && rawFacts.cancelAcknowledged === true && ['confirmed', 'not_required'].includes(String(rawFacts.cleanupStatus))) return finish(4);
  if (!facts) { output.projectionIssues.push('Missing or invalid report cannot be reconstructed from supplied control facts'); return finish(70); }
  if (facts.kind === 'regression' && !facts.expectedCases.length) {
    output.error = { code: 'EMPTY_SUITE', category: 'invalid_input', message: 'Regression start requires a nonempty frozen case set', phase: 'admission', retryability: 'after_correction', dispatchState: 'not_dispatched', evidenceRefs: [] };
    return finish(64);
  }
  const contradictions = consistencyIssues(facts);
  output.projectionIssues.push(...contradictions);
  const runnerFailed = facts.runner.runnerFailed || facts.runner.exitCode !== null && facts.runner.exitCode !== 0 || facts.runner.signal !== null;
  const untrusted = facts.reportTrust !== 'complete' || facts.rawReportTrust !== 'complete' && !facts.reportReconstructed;
  if (runnerFailed || untrusted || facts.internalErrors.length || contradictions.length) return finish(70);
  if (facts.businessFailures.length || facts.cases.some(c => c.businessStatus === 'failed' || c.checks.some(check => check.verdict === 'failed'))) return finish(1);
  const absent = facts.expectedCases.filter(expected => !facts.cases.some(c => c.caseId === expected.caseId));
  if (facts.blockedReasons.length || absent.length || facts.cases.some(c => c.businessStatus === 'blocked' || c.executionStatus === 'blocked' || c.checks.some(check => check.verdict === 'blocked'))) return finish(2);
  if (facts.cancelRequested || facts.cases.some(c => c.businessStatus === 'cancelled' || c.executionStatus === 'cancelled')) return finish(3);
  if (facts.runner.status !== 'exited') { output.projectionIssues.push('Runner has not normally terminated'); return finish(70); }
  if (facts.kind === 'exploration') {
    if (facts.cases.every(c => c.executionStatus === 'completed' && c.businessStatus === 'not_evaluated')) return finish(0, 'exploration_completed');
    return finish(70);
  }
  if (facts.cases.length && facts.cases.every(c => c.businessStatus === 'passed')) return finish(0, 'passed');
  output.projectionIssues.push('No complete, trusted regression pass');
  return finish(70);
}

function record(value: unknown): Record<string, unknown> {
  return value !== null && typeof value === 'object' && !Array.isArray(value) ? value as Record<string, unknown> : {};
}
function items(value: unknown): unknown[] { return Array.isArray(value) ? value : []; }
/** Missing is uncollected OR lost: only executed/collected facts make it uncertain.
 * Partial explicitly records attempted/incomplete collection. A pre-dispatch block
 * or a blocked/cancelled check with no matcher/capture need not fabricate evidence.
 * UI global tree completeness is separate; Device determines condition sufficiency.
 * Unrelated schema corruption never erases separately recognizable uncertainty.
 */
function knownUncertainty(input: unknown): boolean {
  const facts = record(input);
  const common = (v: Record<string, unknown>) => v.cleanupStatus === 'unresolved' || items(v.unknownOperationIds).some(id => Identity.safeParse(id).success);
  return common(facts) || items(facts.evidenceIssues).some(issue => typeof issue === 'string') ||
    items(facts.missingCases).some(c => record(c).reason === 'evidence_missing') || items(facts.cases).some(rawCase => {
      const c = record(rawCase), checks = items(c.checks);
      const executed = ['completed', 'failed', 'unknown'].includes(String(c.executionStatus)) || checks.some(checkWasExecuted);
      return common(c) || c.evidenceStatus === 'partial' || c.evidenceStatus === 'missing' && executed ||
        c.executionStatus === 'unknown' || c.businessStatus === 'uncertain' || checks.some(checkHasUncertainty);
    });
}
function hasUncertainty(facts: Facts): boolean {
  return knownUncertainty(facts) || facts.cases.some(c =>
    ['completed', 'failed'].includes(c.executionStatus) && (facts.expectedCases.find(expected => expected.caseId === c.caseId)?.checkIds ?? c.expectedCheckIds).some(id => !c.checks.some(check => check.checkId === id)) ||
    (facts.expectedCaseChecks.find(expected => expected.caseId === c.caseId)?.expectedCheckInstances ?? c.expectedCheckInstances).some(expected => !c.checks.some(check => sameCheckInstance(check, expected))));
}
function consistencyIssues(facts: Facts): string[] {
  const issues: string[] = [];
  const expectedIds = facts.expectedCases.map(c => c.caseId);
  for (const ids of [expectedIds, facts.cases.map(c => c.caseId), facts.missingCases.map(c => c.caseId), facts.expectedCaseChecks.map(c => c.caseId), facts.expectedCaseChecks.map(c => c.attemptId)]) if (new Set(ids).size !== ids.length) issues.push('Duplicate expected/result/missing case or Attempt identity');
  for (const graph of facts.expectedCaseChecks) {
    const frozen = facts.expectedCases.find(expected => expected.caseId === graph.caseId);
    if (!frozen || graph.caseVersionId !== frozen.versionId || graph.expectedCheckInstances.some(instance => !frozen.checkIds.includes(instance.checkId))) issues.push(`Unexpected expected-instance graph: ${graph.caseId}`);
  }
  for (const c of facts.cases) {
    const frozen = facts.expectedCases.find(expected => expected.caseId === c.caseId);
    if (!frozen || c.kind !== facts.kind || c.caseVersionId !== frozen.versionId) issues.push(`Unexpected result case/kind/version: ${c.caseId}`);
    if (frozen && (frozen.checkIds.length !== c.expectedCheckIds.length || frozen.checkIds.some(id => !c.expectedCheckIds.includes(id)))) issues.push(`Worker changed the frozen check denominator: ${c.caseId}`);
    const graph = facts.expectedCaseChecks.find(expected => expected.caseId === c.caseId);
    if (!graph || graph.attemptId !== c.attemptId || graph.generation !== c.generation || graph.expectedCheckInstances.length !== c.expectedCheckInstances.length || graph.expectedCheckInstances.some(expected => !c.expectedCheckInstances.some(instance => sameCheckInstance(expected, instance)))) issues.push(`Worker changed the durable check-instance denominator: ${c.caseId}`);
  }
  for (const c of facts.missingCases) if (!expectedIds.includes(c.caseId) || facts.cases.some(r => r.caseId === c.caseId)) issues.push(`Contradictory missing case: ${c.caseId}`);
  for (const id of expectedIds) if (!facts.cases.some(c => c.caseId === id) && !facts.missingCases.some(c => c.caseId === id)) issues.push(`Unaccounted frozen case: ${id}`);
  if (facts.cancelConfirmed && (!facts.cancelRequested || !facts.cancelAcknowledged)) issues.push('Cancel confirmation lacks the request/acknowledgement');
  if (facts.rawReportTrust !== 'complete' && facts.reportTrust === 'complete' && !facts.reportReconstructed) issues.push('Incomplete raw report cannot self-certify complete trust');
  return issues;
}
