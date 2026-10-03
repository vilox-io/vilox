/** Capture integrations and adapter extension API. New test execution uses the root session SDK. */
export * from './index.js';
export * from './android-tree.js';
export * from './ios-simulator.js';
export * from './errors.js';
export * from './screen-state.js';
export {sameTargetRegion,findTargetRegion} from './pixels.js';
export * from './video-hub.js';
export {DeviceLock} from './lease.js';
export {wdaAvailable} from './ios-wda.js';
export {validateAppFileMutationOutcome} from './app-file-mutation-ledger.js';

export {validateAppFilePullOutcome,validateAppFilePullChunk,validatePendingAppFilePullOutcomes} from './app-file-pull-store.js';

export {AppFileSourceStore} from './app-file-sources.js';
export {AppFilePushLedger,validateAppFilePushOutcome} from './app-file-push-ledger.js';
