import { appTasks } from '@ohos/hvigor-ohos-plugin';
import { execFileSync } from 'child_process';
import { resolve } from 'path';

// Reject stale product metadata before app tasks can package it.
execFileSync('python3', [resolve(__dirname, '../../../scripts/sync-lab.py'), '--check'], { stdio: 'inherit' });
export default { system: appTasks, plugins: [] };
