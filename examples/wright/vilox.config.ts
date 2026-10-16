import {defineConfig} from '@vilox/wright';

export default defineConfig({
  testDir: 'tests',
  workers: 3,
  retries: 1,
  reporters: ['line', 'json', 'junit', 'html'],
  targets: [
    {name: 'android', restartApp: true, project: {id: 'vilox-demo-android', name: 'Vilox Demo Android', appId: 'dev.vilox.demo', platform: 'android'}},
    {name: 'ios', restartApp: true, project: {id: 'vilox-demo-ios', name: 'Vilox Demo iOS', appId: 'dev.vilox.demo', platform: 'ios'}},
    {name: 'harmony', restartApp: true, project: {id: 'vilox-demo-harmony', name: 'Vilox Demo HarmonyOS', appId: 'dev.vilox.demo', platform: 'harmony'}},
  ],
});
