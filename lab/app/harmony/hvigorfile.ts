import { appTasks } from '@ohos/hvigor-ohos-plugin';
import { readFileSync } from 'fs';
import { resolve } from 'path';

// scripts/build-harmony.py temporarily stamps the build number into app.json5
// for this build.
const buildNumber = process.env.VILOX_LAB_VERSION_CODE;
if (buildNumber === undefined) { throw new Error('Lab build number was not applied'); }
const manifest = JSON.parse(readFileSync(resolve(__dirname, 'AppScope/app.json5'), 'utf8'));
if (String(manifest.app.versionCode) !== buildNumber) { throw new Error('Lab build number was not applied'); }
export default { system: appTasks, plugins: [] };
