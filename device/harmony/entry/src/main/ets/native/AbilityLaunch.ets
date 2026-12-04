import { abilityDelegatorRegistry } from '@kit.TestKit';

function shellWord(value: string): string {
  if (value.indexOf('\u0000') >= 0) { throw new Error('ability_argument_unrepresentable'); }
  return "'" + value.replace(/'/g, "'\"'\"'") + "'";
}

function appendParameters(command: string, parameters?: Record<string, string>): string {
  if (parameters) {
    for (const key of Object.keys(parameters).sort()) {
      const value = parameters[key];
      // aa parses --ps through getopt and treats option-looking values as
      // options even after shell quoting. Reserved control keys are not plain
      // Want string parameters on this tool path. Reject before any dispatch.
      if (!/^[A-Za-z_][A-Za-z0-9_.]*$/.test(key) || key === 'perfCmd' || key === 'debugApp' || key === 'isDelegatorCall' || typeof value !== 'string' || value.startsWith('-')) { throw new Error('ability_argument_unrepresentable'); }
      command += value === '' ? ' --psn ' + shellWord(key) : ' --ps ' + shellWord(key) + ' ' + shellWord(value);
    }
  }
  return command;
}

export function abilityLaunchCommand(app: string, ability: string, parameters?: Record<string, string>): string {
  if (!/^[A-Za-z0-9_.]+$/.test(app) || !/^[A-Za-z0-9_.$]+$/.test(ability)) { throw new Error('ability_identity_invalid'); }
  // Keep the first token literal: executeShellCommand checks its aa allowlist.
  return appendParameters('aa start -b ' + shellWord(app) + ' -a ' + shellWord(ability), parameters);
}

// Omitting -a is an implicit Want. Bundle scope plus the launcher action is
// the official home-entry launch; adding entity.system.home makes this build's
// system AppSelector offer the target as an external opener instead of
// starting its PAGE ability.
export function implicitHomeLaunchCommand(app: string, parameters?: Record<string, string>): string {
  if (!/^[A-Za-z0-9_.]+$/.test(app)) { throw new Error('ability_identity_invalid'); }
  return appendParameters('aa start -b ' + shellWord(app) + ' -A ohos.want.action.home', parameters);
}

export function abilityCommandCompletion(result: abilityDelegatorRegistry.ShellCmdResult | undefined, operation: string): string {
  // The official shell executor returns pclose's wait status; -1 is also the
  // explicit timeout result and does not prove its command process has exited.
  if (!result || !Number.isInteger(result.exitCode) || result.exitCode < 0 || result.exitCode > 65535 || (result.exitCode & 127) !== 0 || typeof result.stdResult !== 'string') { return 'unconfirmed'; }
  if (result.exitCode !== 0) { return 'failed'; }
  // Exact official aa completion messages, not arbitrary substring matches.
  const lines = result.stdResult.split(/\r?\n/).filter((line: string) => line !== '');
  const success = operation === 'launch' ? 'start ability successfully.' : 'force stop process successfully.';
  if (lines.length === 1 && lines[0] === success) { return 'completed'; }
  if (operation === 'launch' && lines.length > 0 && lines[0] === 'error: failed to start ability.') { return 'failed'; }
  // Terminate is idempotent: the target end state is the App not running.
  // aa exits 0 with a deterministic error body when the package is absent or
  // its process is not running; both already satisfy that end state, so they
  // are a completed no-op rather than an unconfirmed effect. Any other body
  // stays unconfirmed.
  if (operation === 'terminate' && lines.length > 0 && lines[0] === 'error: failed to force stop process.' && result.stdResult.indexOf('10104002') >= 0) { return 'completed'; }
  return 'unconfirmed';
}
