import { defineConfig } from '@vilox/wright';

export default defineConfig({
  app: {
    android: { id: 'dev.vilox.demo' },
    ios: { id: 'dev.vilox.demo' },
    harmony: { id: 'dev.vilox.demo', abilityName: 'EntryAbility', launchType: 'singleton', webviewPort: 9222 },
  },
  assets: ['data/tiers.csv', 'flows/login.flow.yaml', 'mocks/demo.mockset.yaml'],
  network: { mockset: 'mocks/demo.mockset.yaml' },
  policy: { flaky: 'strict' },
  run: { retry: { max: 0 } },
});
