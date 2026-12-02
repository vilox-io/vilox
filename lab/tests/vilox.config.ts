import { defineConfig } from '@vilox/test';

// Vilox Lab suite. The suite reaches the backend at https://lab.vilox.test:9443
// through the device proxy; lab/run.py configures the workspace.
export default defineConfig({
  app: {
    android: { id: 'dev.vilox.lab' },
    ios: { id: 'dev.vilox.lab' },
    harmony: { id: 'dev.vilox.lab', abilityName: 'EntryAbility', launchType: 'singleton', webviewPort: 9222 },
  },
  policy: { flaky: 'strict' },
  // Lab preserves the first failure; explicit crash recovery is a scenario step.
  run: { retry: { max: 0 } },
});
