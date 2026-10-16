import {TestReportSchema,type RunAttempt,type EvidenceBundle,type TestReport,type TestPlan} from './contracts.js';
import {id} from './identity.js';

export class ReportBuilder {
  build(attempt: RunAttempt, evidence: EvidenceBundle, baseline?: TestReport,plan?:TestPlan,executionReceiptId?:string): TestReport {
    const counts = {total: attempt.results.length, passed: 0, failed: 0, blocked: 0, inconclusive: 0};
    for (const result of attempt.results) counts[result.verdict]++;
    const regressions = baseline ? attempt.results.flatMap(result => {
      const previous = baseline.caseResults.find(candidate => candidate.caseId === result.caseId);
      return previous && previous.verdict !== result.verdict ? [{caseId: result.caseId, previous: previous.verdict, current: result.verdict}] : [];
    }) : [];
    return TestReportSchema.parse({
      id: id('report'),
      executionReceiptId,
      acceptance:acceptanceCoverage(plan,attempt,evidence),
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

function acceptanceCoverage(plan:TestPlan|undefined,attempt:RunAttempt,evidence:EvidenceBundle):NonNullable<TestReport['acceptance']>{
  const purpose=plan?.definition?.purpose??'unspecified';
  if(evidence.attemptId!==attempt.id)throw new Error('Report evidence belongs to another attempt');
  const ownedEvidence=new Set([...evidence.observationIds,...evidence.actionEventIds,...evidence.networkFlowIds,...evidence.artifacts]);
  const declared=plan?.definition?.requirements??[];
  const requirements=declared.map(requirement=>{
    const results=attempt.results.filter(c=>c.caseId===requirement.caseId),result=results.length===1?results[0]:undefined;
    const cases=plan?.cases.filter(c=>c.id===requirement.caseId)??[],testCase=cases.length===1?cases[0]:undefined;
    const checks=requirement.checkIds.map(id=>{const matches=result?.checks.filter(c=>c.checkId===id);return matches?.length===1?matches[0]:undefined;});
    const unique=declared.filter(r=>r.id===requirement.id).length===1&&new Set(requirement.checkIds).size===requirement.checkIds.length;
    const bindings=unique&&testCase&&requirement.checkIds.every(id=>testCase.checks.filter(c=>c.id===id).length===1);
    const proved=bindings&&checks.every(c=>c?.verdict==='passed'&&!c.reviewRequired&&c.evidenceIds.length&&c.evidenceIds.every(id=>ownedEvidence.has(id)))&&result?.status==='completed'&&result.verdict==='passed'&&!result.error&&!result.outcome&&(!result.codeCleanup||result.codeCleanup==='complete');
    const status=!results.length?'uncovered' as const:result?.status==='blocked'?'blocked' as const:checks.some(c=>c?.verdict==='failed')?'failed' as const:checks.some(c=>c?.verdict==='blocked')?'blocked' as const:proved?'proved' as const:'inconclusive' as const;
    return{id:requirement.id,caseId:requirement.caseId,checkIds:requirement.checkIds,status,evidenceIds:[...new Set(checks.flatMap(c=>c?.evidenceIds??[]))]};
  });
  const status=purpose==='unspecified'?'not_declared' as const:purpose!=='business'?'not_business' as const:requirements.some(r=>r.status==='failed')?'failed' as const:requirements.some(r=>r.status==='blocked')?'blocked' as const:requirements.length&&requirements.every(r=>r.status==='proved')&&attempt.status==='completed'&&attempt.verdict==='passed'&&attempt.cleanup?.status==='complete'?'complete' as const:'partial' as const;
  return{purpose,status,requirements};
}
