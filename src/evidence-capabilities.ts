import type {Check,Suite} from './contracts.js';

const uiOnlyKinds=new Set<Check['kind']>(['ui_text','ui_element','ui_geometry','foreground','visual']);

export function needsNetworkEvidence(check:Pick<Check,'kind'>){return !uiOnlyKinds.has(check.kind);}
export function needsMockInput(check:Pick<Check,'kind'|'direction'|'phase'|'requiresMock'>){
 const outgoing=['network_field','network_count','event_count'].includes(check.kind)&&check.direction==='request';
 return check.requiresMock===true||check.requiresMock!==false&&check.phase==='final'&&!outgoing&&check.kind!=='mock_hit';
}
export function suiteNeedsNetworkEvidence(suite:Pick<Suite,'cases'>){return suite.cases.some(testCase=>testCase.checks.some(needsNetworkEvidence));}
