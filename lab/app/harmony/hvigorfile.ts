import { appTasks } from '@ohos/hvigor-ohos-plugin';
import { readFileSync } from 'fs';
import { resolve } from 'path';

// build.py temporarily stamps the build number into app.json5 for command-line
// builds. DevEco sync and GUI builds never set it, so the guard only rejects
// when the stamp is present but does not match — never because it is absent.
const buildNumber = process.env.VILOX_LAB_VERSION_CODE;
if (buildNumber !== undefined) {
  const manifest = JSON.parse(readFileSync(resolve(__dirname, 'AppScope/app.json5'), 'utf8'));
  if (String(manifest.app.versionCode) !== buildNumber) { throw new Error('Lab build number was not applied'); }
}
export default { system: appTasks, plugins: [] };
