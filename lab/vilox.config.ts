import { defineConfig } from '@vilox/test';

export default defineConfig({
  app: {
    android: {
      id: 'dev.vilox.lab',
      artifact: 'app/android/app/build/outputs/apk/webviewAcceptance/app-webviewAcceptance.apk',
    },
    ios: {
      id: 'dev.vilox.lab',
      artifact: { simulator: '.checks/ios/Build/Products/Debug-iphonesimulator/ViloxLab.app' },
    },
    harmony: {
      id: 'dev.vilox.lab',
      abilityName: 'EntryAbility',
      launchType: 'singleton',
      webviewPort: 9222,
      artifact: 'app/harmony/entry/build/default/outputs/default/entry-default-unsigned.hap',
    },
  },
  policy: { flaky: 'strict' },
});
