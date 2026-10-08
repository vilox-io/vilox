import {TestReportSchema,type RunAttempt,type EvidenceBundle,type TestReport} from './contracts.js';
import {id} from './identity.js';

export class ReportBuilder {
  build(attempt: RunAttempt, evidence: EvidenceBundle, baseline?: TestReport): TestReport {
    const counts = {total: attempt.results.length, passed: 0, failed: 0, blocked: 0, inconclusive: 0};
    for (const result of attempt.results) counts[result.verdict]++;
    const regressions = baseline ? attempt.results.flatMap(result => {
      const previous = baseline.caseResults.find(candidate => candidate.caseId === result.caseId);
      return previous && previous.verdict !== result.verdict ? [{caseId: result.caseId, previous: previous.verdict, current: result.verdict}] : [];
    }) : [];
    return TestReportSchema.parse({
      id: id('report'),
      attemptId: attempt.id,
      projectId: attempt.projectId,
      planId: attempt.planId,
      verdict: attempt.verdict,
      caseResults: attempt.results,
      evidenceBundleId: evidence.id,
      summary: counts,
      baselineReportId: baseline?.id,
      regressions,
      createdAt: new Date().toISOString(),
    });
  }
}
