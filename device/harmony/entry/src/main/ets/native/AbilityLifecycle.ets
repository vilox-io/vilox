import { abilityDelegatorRegistry } from '@kit.TestKit';
import systemDateTime from '@ohos.systemDateTime';
import { nativeSDKCode } from './NativeReadError';
import { ExecutionAdmissionFailure, ExecutionStopped } from './ExecutionSession';

export interface LifecycleTime {
  now(): number;
  wait(durationMs: number): Promise<void>;
}
class SystemLifecycleTime implements LifecycleTime {
  now(): number { return systemDateTime.getUptime(systemDateTime.TimeType.STARTUP, false); }
  async wait(durationMs: number): Promise<void> {
    await new Promise<void>((resolve: () => void) => setTimeout(resolve, durationMs));
  }
}
export interface AbilityIdentity {
  userId: string; missionId: string; recordId: string; startTime: string; bundleName: string; abilityName: string;
}
export interface AbilityRecord extends AbilityIdentity { state: string; }
interface ParsedRecord {
  userId: string; missionId: string; recordId: string;
  startTime?: string; bundleName?: string; abilityName?: string; kind?: string; state?: string;
}
export interface AbilityLifecycleQuery {
  bundleName: string; abilityName?: string; state: 'FOREGROUND' | 'BACKGROUND'; expected?: AbilityIdentity;
}
export interface AbilityLifecycleResult {
  status: 'confirmed' | 'not_observed' | 'identity_changed' | 'read_failed' | 'stopped';
  reason?: string; record?: AbilityRecord;
}
export interface AbilityLifecycleDiagnostic {
  phase: string; direction: string; timeoutMs: number; samples: number; readAPI: string; status: string;
  elapsedMs: number; remainingMs: number; reason?: string; record?: AbilityRecord;
  exitCode?: number; drained?: boolean; sdkCode?: number;
}

class LifecycleReadFailure extends Error {
  constructor(code: string) { super(code); }
}

function completeRecord(record: ParsedRecord): AbilityRecord | undefined {
  if (record.bundleName === undefined || record.abilityName === undefined || record.kind === undefined ||
      record.state === undefined || record.startTime === undefined) { throw new LifecycleReadFailure('aa_page_record_incomplete'); }
  if (record.kind !== 'PAGE') { return undefined; }
  return { userId: record.userId, missionId: record.missionId, recordId: record.recordId, startTime: record.startTime,
    bundleName: record.bundleName, abilityName: record.abilityName, state: record.state };
}

// aa -l is the AbilityManager's mission/AbilityRecord dump. In particular,
// "app state" is process state and must never substitute for PAGE "state".
function parseAbilityRecords(text: string): Array<AbilityRecord> {
  const records: Array<AbilityRecord> = [];
  let userId: string | undefined;
  let missionId: string | undefined;
  let record: ParsedRecord | undefined;
  let inList = false;
  let lists = 0;
  const finish = (): void => {
    if (record !== undefined) {
      const complete = completeRecord(record);
      if (complete !== undefined) { records.push(complete); }
      record = undefined;
    }
  };
  for (const line of text.split(/\r?\n/)) {
    if (line === '') { continue; }
    const user = /^User ID #([0-9]+)$/.exec(line);
    if (user) {
      if (inList) { throw new LifecycleReadFailure('aa_mission_list_incomplete'); }
      userId = user[1]; missionId = undefined; continue;
    }
    if (line === '  current mission lists:{') {
      if (userId === undefined || inList) { throw new LifecycleReadFailure('aa_mission_list_invalid'); }
      inList = true; lists++; continue;
    }
    if (line === ' }') {
      if (!inList) { throw new LifecycleReadFailure('aa_mission_list_invalid'); }
      finish(); inList = false; userId = undefined; missionId = undefined; continue;
    }
    if (!inList || userId === undefined) { throw new LifecycleReadFailure('aa_mission_output_invalid'); }
    const mission = /^    Mission ID #([0-9]+)(?:  .*)?$/.exec(line);
    if (mission) { finish(); missionId = mission[1]; continue; }
    const identity = /^      AbilityRecord ID #([0-9]+)$/.exec(line);
    if (identity) {
      if (missionId === undefined) { throw new LifecycleReadFailure('aa_mission_identity_missing'); }
      finish(); record = { userId: userId, missionId: missionId, recordId: identity[1] }; continue;
    }
    if (record === undefined) { throw new LifecycleReadFailure('aa_ability_identity_missing'); }
    const field = /^        (main name|bundle name|ability type) \[([^\]\r\n]+)\]$/.exec(line);
    if (field) {
      if (field[1] === 'main name') {
        if (record.abilityName !== undefined) { throw new LifecycleReadFailure('aa_ability_field_duplicate'); }
        record.abilityName = field[2];
      } else if (field[1] === 'bundle name') {
        if (record.bundleName !== undefined) { throw new LifecycleReadFailure('aa_ability_field_duplicate'); }
        record.bundleName = field[2];
      } else {
        if (record.kind !== undefined) { throw new LifecycleReadFailure('aa_ability_field_duplicate'); }
        record.kind = field[2];
      }
      continue;
    }
    const state = /^        state #([A-Z_]+)  start time \[([0-9]+)\]$/.exec(line);
    if (state) {
      if (record.state !== undefined) { throw new LifecycleReadFailure('aa_ability_field_duplicate'); }
      record.state = state[1]; record.startTime = state[2]; continue;
    }
    if (/^        (?:main name|bundle name|ability type|state #)/.test(line)) {
      throw new LifecycleReadFailure('aa_ability_field_invalid');
    }
  }
  if (inList || userId !== undefined || lists === 0) { throw new LifecycleReadFailure('aa_mission_list_incomplete'); }
  return records;
}

function sameAbility(left: AbilityIdentity, right: AbilityIdentity): boolean {
  return left.userId === right.userId && left.missionId === right.missionId && left.recordId === right.recordId &&
    left.startTime === right.startTime && left.bundleName === right.bundleName && left.abilityName === right.abilityName;
}
function selectAbility(records: Array<AbilityRecord>, query: AbilityLifecycleQuery): AbilityLifecycleResult {
  const candidates = records.filter((record: AbilityRecord): boolean => record.bundleName === query.bundleName &&
    (query.abilityName === undefined || record.abilityName === query.abilityName));
  if (query.expected !== undefined) {
    if (candidates.length === 0) { return { status: 'not_observed', reason: 'target_missing' }; }
    const exact = candidates.filter((record: AbilityRecord): boolean => sameAbility(record, query.expected!));
    if (exact.length !== 1) { return { status: 'identity_changed', reason: exact.length === 0 ? 'target_replaced' : 'target_ambiguous' }; }
    const record = exact[0];
    return { status: record.state === query.state ? 'confirmed' : 'not_observed', reason: 'target_state', record: record };
  }
  // A standalone launch may create a record. Select its unique foreground
  // PAGE, never an unrelated background instance of the same ability.
  const matching = candidates.filter((record: AbilityRecord): boolean => record.state === query.state);
  if (matching.length === 1) { return { status: 'confirmed', record: matching[0] }; }
  return { status: 'not_observed', reason: matching.length > 1 ? 'target_ambiguous' : candidates.length === 0 ? 'target_missing' : 'target_state' };
}

// One reader for both lifecycle directions; no AAMS window inventory fallback.
// Pure reads await the shell executor's actual pclose without an SDK timeout.
// Stop and the original operation deadline close admission while this task keeps
// its SDK lane until the read and cleanup drain; late samples cannot prove success.
export class AbilityLifecycle {
  private deadline: number;
  private current: () => void;
  private unsettled: () => void;
  private diagnostic: (sample: AbilityLifecycleDiagnostic) => void;
  private time: LifecycleTime;
  constructor(deadline: number, current: () => void, unsettled: () => void, diagnostic: (sample: AbilityLifecycleDiagnostic) => void,
    time: LifecycleTime = new SystemLifecycleTime()) {
    this.deadline = deadline; this.current = current; this.unsettled = unsettled; this.diagnostic = diagnostic; this.time = time;
  }
  async read(query: AbilityLifecycleQuery): Promise<AbilityLifecycleResult> {
    return this.observe(query, false);
  }
  async awaitState(query: AbilityLifecycleQuery): Promise<AbilityLifecycleResult> {
    return this.observe(query, true);
  }
  private async observe(query: AbilityLifecycleQuery, waitForState: boolean): Promise<AbilityLifecycleResult> {
    const started = this.time.now();
    let previous = started;
    const deadline = this.deadline;
    const timeoutMs = Math.max(0, deadline - started);
    let samples = 0;
    let readAPI = 'clock';
    let exitCode: number | undefined;
    let drained: boolean | undefined;
    let sdkCode: number | undefined;
    let result: AbilityLifecycleResult = { status: 'not_observed', reason: 'budget_exhausted' };
    const report = (phase: string): void => {
      this.diagnostic({ phase: phase, direction: query.state, timeoutMs: timeoutMs, samples: samples, readAPI: readAPI,
        status: result.status, reason: result.reason, record: result.record, elapsedMs: previous - started,
        remainingMs: Math.max(0, deadline - previous), exitCode: exitCode, drained: drained, sdkCode: sdkCode });
    };
    const finish = (): AbilityLifecycleResult => { report('finished'); return result; };
    const remaining = (): number => {
      const now = this.time.now();
      if (!Number.isFinite(now) || now < previous) { throw new LifecycleReadFailure('ability_lifecycle_clock_unavailable'); }
      previous = now; return Math.max(0, deadline - now);
    };
    const fail = (error: Object, reason: string): AbilityLifecycleResult => {
      sdkCode = nativeSDKCode(error);
      let failure = error;
      try { remaining(); this.current(); } catch (currentError) { failure = currentError as Object; }
      result = drained === false ? { status: 'read_failed', reason: 'shell_completion_unconfirmed' } :
        failure instanceof ExecutionStopped ? { status: 'stopped' } :
        failure instanceof ExecutionAdmissionFailure && failure.code === 'TIMEOUT' ?
          { status: 'not_observed', reason: 'budget_exhausted' } :
          { status: 'read_failed', reason: failure instanceof LifecycleReadFailure ? failure.message : reason };
      return finish();
    };
    if (!Number.isFinite(started) || started < 0 || !Number.isFinite(deadline)) {
      result = { status: 'read_failed', reason: 'clock_unavailable' }; return finish();
    }
    report('started');
    while (true) {
      try {
        this.current();
        const budget = remaining();
        if (budget === 0) { return finish(); }
        readAPI = 'AbilityDelegator.executeShellCommand(aa dump -l)'; samples++;
        exitCode = undefined; drained = undefined; sdkCode = undefined;
        let shell: abilityDelegatorRegistry.ShellCmdResult;
        const delegator = abilityDelegatorRegistry.getAbilityDelegator();
        try {
          shell = await delegator.executeShellCommand('aa dump -l', 0);
        } catch (error) {
          this.unsettled(); drained = false; throw error as Error;
        }
        exitCode = shell?.exitCode;
        drained = shell !== undefined && Number.isInteger(exitCode) && exitCode! >= 0 && exitCode! <= 65535 && (exitCode! & 127) !== 127;
        if (!drained) { this.unsettled(); }
        remaining();
        this.current();
        if (!drained) { result = { status: 'read_failed', reason: 'shell_completion_unconfirmed' }; return finish(); }
        if (exitCode !== 0) { result = { status: 'read_failed', reason: 'shell_exit_error' }; return finish(); }
        readAPI = 'aa.PAGE.lifecycle';
        if (typeof shell.stdResult !== 'string') { throw new LifecycleReadFailure('aa_mission_output_invalid'); }
        const observed = selectAbility(parseAbilityRecords(shell.stdResult), query);
        const budgetAfter = remaining();
        this.current();
        result = budgetAfter === 0 ? { status: 'not_observed', reason: 'budget_exhausted', record: observed.record } : observed;
        if (result.status !== 'not_observed' || !waitForState || budgetAfter === 0) { return finish(); }
      } catch (error) {
        return fail(error as Object, 'lifecycle_read_failed');
      }
      report('sample');
      try {
        this.current();
        const budget = remaining();
        if (budget === 0) { return finish(); }
        readAPI = 'condition_wait';
        await this.time.wait(Math.min(50, budget));
      } catch (error) {
        return fail(error as Object, 'condition_wait_failed');
      }
    }
  }
}
