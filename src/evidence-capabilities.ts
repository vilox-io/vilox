import type {Check,Suite} from './contracts.js';

const uiOnlyKinds=new Set<Check['kind']>(['ui_text','ui_element','ui_geometry','foreground','visual']);

export function needsNetworkEvidence(check:Pick<Check,'kind'>){return !uiOnlyKinds.has(check.kind);}
export function suiteNeedsNetworkEvidence(suite:Pick<Suite,'cases'>){return suite.cases.some(testCase=>testCase.checks.some(needsNetworkEvidence));}
