import {mkdirSync, writeFileSync} from 'node:fs';
import path from 'node:path';
import type {Reporter, TestCase, TestResult, FullResult, FullConfig, Suite} from '@playwright/test/reporter';
import type {CaseResult} from './contract.js';

const precedence = ['cancelled', 'uncertain', 'failed', 'blocked', 'passed'] as const;
export default class EvidenceReporter implements Reporter {
  private cases: Array<{title: string; status: string; verdict: CaseResult['verdict']; attempt: number; durationMs: number; result?: unknown; errors: string[]}> = [];
  private errors: string[] = [];
  private expected = new Set<string>();
  private finished = new Set<string>();
  constructor(private options: {outputFile: string}) {}
  onBegin(_config: FullConfig, suite: Suite) { this.expected = new Set(suite.allTests().map(test => test.id)); }
  onError(error: {message?: string}) { this.errors.push(error.message ?? 'Worker error'); }
  onTestEnd(test: TestCase, result: TestResult) {
    this.finished.add(test.id);
    let detail: CaseResult | undefined;
    const attached = result.attachments.find(a => a.name === 'vela-case-result');
    try { if (attached?.body) detail = JSON.parse(attached.body.toString()); } catch {}
    const annotation = result.annotations.find(a => a.type === 'vela.verdict')?.description;
    let verdict: CaseResult['verdict'] = precedence.includes(annotation as CaseResult['verdict']) ? annotation as CaseResult['verdict'] : 'blocked';
    if (result.status === 'interrupted') verdict = 'cancelled';
    else if (result.status === 'timedOut') verdict = 'uncertain';
    else if (verdict === 'passed' && (result.status !== 'passed' || detail?.verdict !== 'passed' ||
      !Array.isArray(detail.checks) || !detail.checks.length || detail.checks.some(check => check?.verdict !== 'passed' || typeof check.snapshotId !== 'string' || !check.snapshotId))) verdict = 'uncertain';
    this.cases.push({title: test.title, status: result.status, verdict, attempt: result.retry, durationMs: result.duration, result: detail, errors: result.errors.map(e => e.message ?? 'Unknown error')});
  }
  onEnd(result: FullResult) {
    const missing = [...this.expected].filter(id => !this.finished.has(id));
    let verdict: CaseResult['verdict'] = !this.cases.length ? 'blocked' : precedence.find(v => this.cases.some(c => c.verdict === v))!;
    if (result.status === 'interrupted') verdict = 'cancelled';
    else if (result.status === 'timedout') verdict = 'uncertain';
    else if (verdict === 'passed' && (result.status !== 'passed' || this.errors.length || missing.length)) verdict = 'uncertain';
    mkdirSync(path.dirname(this.options.outputFile), {recursive: true});
    writeFileSync(this.options.outputFile, JSON.stringify({schemaVersion: 1, kind: 'vela.regression-result', verdict, runnerStatus: result.status, durationMs: result.duration, expectedCases: this.expected.size, missingCases: missing, cases: this.cases, errors: this.errors}, null, 2) + '\n', {mode: 0o600});
  }
}
