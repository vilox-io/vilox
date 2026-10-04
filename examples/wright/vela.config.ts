import {defineConfig} from '@vela/wright';

export default defineConfig({
  testDir: 'tests',
  workers: 3,
  retries: 1,
  reporters: ['line', 'json', 'junit', 'html'],
  targets: [
    {name: 'android', project: {id: 'vela-demo-android', name: 'Vela Demo Android', appId: 'dev.vela.demo', platform: 'android'}},
    {name: 'ios', project: {id: 'vela-demo-ios', name: 'Vela Demo iOS', appId: 'dev.vela.demo', platform: 'ios'}},
    {name: 'harmony', project: {id: 'vela-demo-harmony', name: 'Vela Demo HarmonyOS', appId: 'dev.vela.demo', platform: 'harmony'}},
  ],
});
