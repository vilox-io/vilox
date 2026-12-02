import UIAbility from '@ohos.app.ability.UIAbility';
import window from '@ohos.window';
import Want from '@ohos.app.ability.Want';
import preferences from '@ohos.data.preferences';
import util from '@ohos.util';
import process from '@ohos.process';
import hilog from '@ohos.hilog';
import { openDeepLink } from '../pages/LabState';
import { labRotation } from '../pages/RotationFixture';

// Launch arguments (spec.yaml app.launchArguments) arrive as want parameters.
// Deep links arrive as want.uri. Everything is published through AppStorage.
let processCounted = false;
const processId = process.pid.toString() + ':' + util.generateRandomUUID();
let configureSequence = 0;

interface LaunchParameterFact {
  present: boolean; type: string; nonEmpty: boolean; storagePresent: boolean; matchesExpected?: boolean;
}

function launchParameterFact(want: Want, key: string, expected?: Object): LaunchParameterFact {
  const value = want.parameters?.[key];
  const stored = AppStorage.get<Object>(key);
  return { present: want.parameters !== undefined && Object.keys(want.parameters).includes(key),
    type: value === null ? 'null' : typeof value, nonEmpty: typeof value === 'string' && value.length > 0,
    storagePresent: stored !== undefined, matchesExpected: expected === undefined ? undefined : stored === expected };
}

export default class EntryAbility extends UIAbility {
  private backgrounded = false;

  private configure(want: Want, phase: string): void {
    const sequence = ++configureSequence;
    const server = want.parameters?.['labServer'];
    const delay = want.parameters?.['labRenderDelay'];
    const instance = want.parameters?.['labServerInstance'];
    const proxy = want.parameters?.['labProxy'];
    const run = want.parameters?.['labRun'];
    const startup = want.parameters?.['labStartup'];
    // This launch owns the setting; an absent/off argument clears an earlier on.
    AppStorage.setOrCreate<boolean>('labStartup', startup === 'on');
    const tls = want.parameters?.['labFixtureTLS'];
    AppStorage.setOrCreate<string>('labFixtureTLS', typeof tls === 'string' ? tls : '');
    if (typeof server === 'string') { AppStorage.setOrCreate<string>('labServer', server.replace(/\/+$/, '')); }
    if (typeof instance === 'string') { AppStorage.setOrCreate<string>('labServerInstance', instance); }
    if (typeof proxy === 'string') { AppStorage.setOrCreate<string>('labProxy', proxy); }
    if (typeof delay === 'string') { AppStorage.setOrCreate<string>('labRenderDelay', delay); }
    if (typeof run === 'string') { AppStorage.setOrCreate<string>('labRun', run); }
    // Record launch delivery and synchronous storage facts, never parameter contents.
    hilog.info(0x0001, 'ViloxLab', '%{public}s', 'VILOX_LAB_CONFIGURE ' + JSON.stringify({
      phase: phase, processId: processId, pid: process.pid, sequence: sequence,
      coldStarts: AppStorage.get<number>('labColdStarts'),
      server: launchParameterFact(want, 'labServer', typeof server === 'string' ? server.replace(/\/+$/, '') : undefined),
      serverInstance: launchParameterFact(want, 'labServerInstance', typeof instance === 'string' ? instance : undefined),
      proxy: launchParameterFact(want, 'labProxy', typeof proxy === 'string' ? proxy : undefined),
      run: launchParameterFact(want, 'labRun', typeof run === 'string' ? run : undefined),
      startup: launchParameterFact(want, 'labStartup', startup === 'on'),
      renderDelay: launchParameterFact(want, 'labRenderDelay', typeof delay === 'string' ? delay : undefined)
    }));
    if (want.uri !== undefined && want.uri.length > 0) { openDeepLink(want.uri); }
  }

  private countColdStart(): void {
    if (processCounted) { return; }
    processCounted = true;
    // Synchronous preferences so the counter is ready before the first frame.
    const prefs = preferences.getPreferencesSync(this.context, { name: 'lab' });
    AppStorage.setOrCreate<string>('labProcessId', processId);
    AppStorage.setOrCreate<string>('labCrashSource', prefs.getSync('crashSource', 'none') as string);
    const n = (prefs.getSync('coldStarts', 0) as number) + 1;
    prefs.putSync('coldStarts', n);
    prefs.flush();
    AppStorage.setOrCreate<number>('labColdStarts', n);
  }

  onCreate(want: Want): void {
    AppStorage.setOrCreate<number>('labResumes', 0);
    AppStorage.setOrCreate<boolean>('labForeground', true);
    this.countColdStart();
    this.configure(want, 'onCreate');
  }

  onNewWant(want: Want): void { this.configure(want, 'onNewWant'); }

  onBackground(): void {
    this.backgrounded = true;
    AppStorage.setOrCreate<boolean>('labForeground', false);
  }

  onForeground(): void {
    AppStorage.setOrCreate<boolean>('labForeground', true);
    if (!this.backgrounded) { return; }
    this.backgrounded = false;
    AppStorage.setOrCreate<number>('labResumes', (AppStorage.get<number>('labResumes') ?? 0) + 1);
  }

  onWindowStageCreate(stage: window.WindowStage): void {
    labRotation.bind(stage.getMainWindowSync());
    stage.loadContent('pages/Index');
  }

  onWindowStageDestroy(): void { labRotation.unbind(); }
}
