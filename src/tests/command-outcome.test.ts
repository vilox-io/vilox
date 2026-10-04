import { test } from 'node:test';
import assert from 'node:assert/strict';
import { projectCommandOutcome } from '../application/outcome.js';
import { CommandOutcome, type RunOutcomeFacts, type ApplicationError } from '../application/contracts.js';
import { passedFacts } from './support/workspace-fixture.js';

function businessFailure(f: RunOutcomeFacts) {
  f.cases[0]!.businessStatus = 'failed'; f.cases[0]!.checks[0]!.verdict = 'failed'; f.cases[0]!.checks[0]!.matchers[0]!.verdict = 'failed';
  f.businessFailures.push({ caseId: 'case-a', checkId: 'event-count', reason: 'Actual count is 2, expected frozen count is 1' });
}
function cancel(f: RunOutcomeFacts) { f.cancelRequested = true; f.cancelAcknowledged = true; f.cancelConfirmed = true; }
function runnerFailure(f: RunOutcomeFacts) { f.runner.runnerFailed = true; f.runner.exitCode = 9; }
const vectors: { name: string; change?: (f: RunOutcomeFacts) => void; code: number; status?: string }[] = [
  { name: 'complete trusted regression pass', code: 0, status: 'passed' },
  { name: 'business failure', change: businessFailure, code: 1 },
  { name: 'known blocked expected case does not vanish', change: f => { f.cases = []; f.missingCases = [{ caseId: 'case-a', reason: 'blocked', detail: 'Capability refused before execution' }]; }, code: 2 },
  { name: 'explicit blocked reason', change: f => { f.blockedReasons = ['fixture admission rejected']; }, code: 2 },
  { name: 'unknown beats runner/cancel/business failure', change: f => { businessFailure(f); runnerFailure(f); cancel(f); f.unknownOperationIds = ['operation-with-no-native-receipt']; }, code: 3 },
  { name: 'cleanup unresolved beats clean cancel claim', change: f => { cancel(f); f.cleanupStatus = 'unresolved'; }, code: 3 },
  { name: 'case cleanup unresolved beats runner error', change: f => { businessFailure(f); runnerFailure(f); f.cases[0]!.cleanupStatus = 'unresolved'; }, code: 3 },
  { name: 'evidence shortage beats existing business failure and runner error', change: f => { businessFailure(f); runnerFailure(f); f.cases[0]!.checks[0]!.evidenceStatus = 'partial'; f.cases[0]!.evidenceStatus = 'partial'; }, code: 3 },
  { name: 'missing executed check cannot hide behind failed business status', change: f => { businessFailure(f); f.cases[0]!.checks = []; }, code: 3 },
  { name: 'explicit missing evidence case', change: f => { f.cases = []; f.missingCases = [{ caseId: 'case-a', reason: 'evidence_missing', detail: 'Bounded capture unavailable' }]; }, code: 3 },
  { name: 'case uncertain', change: f => { f.cases[0]!.businessStatus = 'uncertain'; f.cases[0]!.executionStatus = 'unknown'; }, code: 3 },
  { name: 'clean confirmed cancel overrides runner exit and business failure', change: f => { businessFailure(f); runnerFailure(f); cancel(f); f.runner.signal = 'SIGTERM'; }, code: 4 },
  { name: 'clean confirmed cancel overrides missing report', change: f => { cancel(f); f.reportTrust = 'missing'; f.rawReportTrust = 'missing'; }, code: 4 },
  { name: 'runner failure preserves business failure but product code is 70', change: f => { businessFailure(f); runnerFailure(f); }, code: 70 },
  { name: 'unreconstructable partial report', change: f => { f.reportTrust = 'partial'; f.rawReportTrust = 'partial'; }, code: 70 },
  { name: 'unreconstructable missing report', change: f => { f.reportTrust = 'missing'; f.rawReportTrust = 'missing'; }, code: 70 },
  { name: 'unreconstructable invalid raw report', change: f => { f.reportTrust = 'invalid'; f.rawReportTrust = 'invalid'; }, code: 70 },
  { name: 'incomplete report cannot self-certify completeness', change: f => { f.rawReportTrust = 'partial'; }, code: 70 },
  { name: 'raw report missing but reconstructed from complete acknowledged facts', change: f => { f.rawReportTrust = 'missing'; f.reportReconstructed = true; }, code: 0, status: 'passed' },
  { name: 'runner exit number is a raw fact, never product business code', change: f => { f.runner.exitCode = 1; }, code: 70 },
  { name: 'signal without confirmed cancellation', change: f => { f.runner.signal = 'SIGKILL'; }, code: 70 },
  { name: 'cancel merely requested does not turn runner failure into clean cancel', change: f => { f.cancelRequested = true; runnerFailure(f); }, code: 70 },
  { name: 'cancel requested but unconfirmed remains uncertain', change: f => { f.cancelRequested = true; }, code: 3 },
  { name: 'missing accepted case with no reconstruction reason', change: f => { f.cases = []; }, code: 70 },
  { name: 'worker reduces required-check denominator', change: f => { f.expectedCases[0]!.checkIds.push('missing-frozen-check'); }, code: 3 },
  { name: 'worker changes frozen case version', change: f => { f.cases[0]!.caseVersionId = 'different-version'; }, code: 70 },
  { name: 'duplicate expected cases', change: f => { f.expectedCases.push(structuredClone(f.expectedCases[0]!)); }, code: 70 },
  { name: 'unexpected extra case cannot fabricate a new denominator', change: f => { f.cases.push({ ...structuredClone(f.cases[0]!), caseId: 'extra' }); }, code: 70 },
  { name: 'internal coordinator failure retains raw failures', change: f => { businessFailure(f); f.internalErrors = ['fact store unavailable at finalization']; }, code: 70 },
  { name: 'runner still running is not a completed pass', change: f => { f.runner.status = 'running'; f.runner.exitCode = null; }, code: 70 },
  { name: 'empty regression is input error EMPTY_SUITE', change: f => { f.expectedCases = []; f.cases = []; }, code: 64 },
];
for (const vector of vectors) test(`outcome precedence: ${vector.name}`, () => {
  const facts = passedFacts(); vector.change?.(facts); const before = structuredClone(facts);
  const output = projectCommandOutcome({ schemaVersion: 2, commandKind: 'wait', runId: 'run', result: facts });
  assert.equal(output.exitCode, vector.code); if (vector.status) assert.equal(output.businessStatus, vector.status);
  assert.deepEqual(facts, before, 'projection is pure'); assert.deepEqual(output.rawResult, before, 'all raw secondary facts remain visible');
  assert.deepEqual(output.result, before); assert.equal(CommandOutcome.safeParse(output).success, true);
  if (vector.code === 64) assert.equal(output.error!.code, 'EMPTY_SUITE');
});

test('successful imports/reads and accepted async starts use 0 without claiming test pass', () => {
  const query = projectCommandOutcome({ schemaVersion: 2, commandKind: 'query', queryResult: { imported: true, runnable: false } });
  assert.equal(query.exitCode, 0); assert.equal(query.businessStatus, 'not_evaluated');
  const success = projectCommandOutcome({ schemaVersion: 2, commandKind: 'completed' });
  assert.equal(success.exitCode, 0); assert.equal(success.businessStatus, 'not_evaluated');
  const result = passedFacts(); businessFailure(result);
  const accepted = projectCommandOutcome({ schemaVersion: 2, commandKind: 'accepted', runId: 'accepted-run', requestId: 'accepted-request', result });
  assert.equal(accepted.exitCode, 0); assert.equal(accepted.commandStatus, 'accepted'); assert.equal(accepted.businessStatus, 'not_evaluated');
  assert.deepEqual(accepted.result!.businessFailures, result.businessFailures);
  assert.equal(projectCommandOutcome({ schemaVersion: 2, commandKind: 'accepted' }).exitCode, 70);
  assert.equal(projectCommandOutcome({ schemaVersion: 1, commandKind: 'query' }).exitCode, 64);
});

for (const [category, expected] of [['invalid_input', 64], ['service_unavailable', 69], ['forbidden', 77], ['internal_error', 70]] as const) test(`command error ${category} -> ${expected}`, () => {
  const error: ApplicationError = { code: category.toUpperCase(), category, message: 'test-only command error', phase: 'admission', retryability: 'after_correction', dispatchState: 'not_dispatched', evidenceRefs: ['retained-debug-reference'] };
  const output = projectCommandOutcome({ schemaVersion: 2, commandKind: 'wait', error });
  assert.equal(output.exitCode, expected); assert.deepEqual(output.error, error);
  assert.equal(projectCommandOutcome({ schemaVersion: 2, commandKind: 'wait', error: { ...error, dispatchState: 'unknown' } }).exitCode, 3);
});

test('malformed/raw passed report cannot manufacture pass or publication and secondary raw facts survive', () => {
  const fakePass = passedFacts(); fakePass.cases[0]!.checks = [];
  const output = projectCommandOutcome({ schemaVersion: 2, commandKind: 'wait', result: fakePass });
  assert.equal(output.exitCode, 70); assert.ok(output.projectionIssues.length); assert.deepEqual(output.rawResult, fakePass);
  const uncertain = { ...fakePass, unknownOperationIds: ['durably-admitted-without-receipt'] };
  assert.equal(projectCommandOutcome({ schemaVersion: 2, commandKind: 'wait', result: uncertain }).exitCode, 3);
  assert.equal(projectCommandOutcome({ schemaVersion: 2, commandKind: 'wait' }).exitCode, 70);
  assert.equal(projectCommandOutcome({ schemaVersion: 2, commandKind: 'query', result: fakePass }).businessStatus, 'not_evaluated');
});

test('completed exploration with no required checks is command success, never regression pass', () => {
  const facts = passedFacts(); facts.kind = 'exploration'; facts.cases[0]!.kind = 'exploration'; facts.expectedCases[0]!.checkIds = []; facts.cases[0]!.expectedCheckIds = []; facts.cases[0]!.expectedCheckInstances = []; facts.expectedCaseChecks[0]!.expectedCheckInstances = []; facts.cases[0]!.checks = []; facts.cases[0]!.businessStatus = 'not_evaluated';
  const output = projectCommandOutcome({ schemaVersion: 2, commandKind: 'wait', result: facts });
  assert.equal(output.exitCode, 0); assert.equal(output.businessStatus, 'exploration_completed'); assert.deepEqual(output.result!.cases[0]!.publications, []);
});

test('unexecuted blocked work is distinct from executed work with missing evidence', () => {
 const facts=passedFacts(), c=facts.cases[0]!;
 c.executionStatus=c.businessStatus='blocked';c.evidenceStatus='missing';c.cleanupStatus='not_required';c.checks=[];c.expectedCheckInstances=[];
 facts.expectedCaseChecks[0]!.expectedCheckInstances=[];facts.cleanupStatus='not_required';facts.runner={status:'not_started',exitCode:null,signal:null,runnerFailed:false};
 assert.equal(projectCommandOutcome({schemaVersion:2,commandKind:'wait',result:facts}).exitCode,2);
 c.executionStatus='completed';
 assert.equal(projectCommandOutcome({schemaVersion:2,commandKind:'wait',result:facts}).exitCode,3);
});
