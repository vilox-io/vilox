import UIAbility from '@ohos.app.ability.UIAbility';
import window from '@ohos.window';
import Want from '@ohos.app.ability.Want';
import preferences from '@ohos.data.preferences';
import util from '@ohos.util';
import process from '@ohos.process';
import { openDeepLink } from '../pages/LabState';

// Launch arguments (spec.yaml app.launchArguments) arrive as want parameters.
// Deep links arrive as want.uri. Everything is published through AppStorage.
let processCounted = false;
const processId = process.pid.toString() + ':' + util.generateRandomUUID();

export default class EntryAbility extends UIAbility {
  private backgrounded = false;

  private configure(want: Want): void {
    const server = want.parameters?.['labServer'];
    const delay = want.parameters?.['labRenderDelay'];
    const instance = want.parameters?.['labServerInstance'];
    const run = want.parameters?.['labRun'];
    const startup = want.parameters?.['labStartup'];
    // This launch owns the setting; an absent/off argument clears an earlier on.
    AppStorage.setOrCreate<boolean>('labStartup', startup === 'on');
    if (typeof server === 'string') { AppStorage.setOrCreate<string>('labServer', server.replace(/\/+$/, '')); }
    if (typeof instance === 'string') { AppStorage.setOrCreate<string>('labServerInstance', instance); }
    if (typeof delay === 'string') { AppStorage.setOrCreate<string>('labRenderDelay', delay); }
    if (typeof run === 'string') { AppStorage.setOrCreate<string>('labRun', run); }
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
    this.configure(want);
  }

  onNewWant(want: Want): void { this.configure(want); }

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

  onWindowStageCreate(stage: window.WindowStage): void { stage.loadContent('pages/Index'); }
}
