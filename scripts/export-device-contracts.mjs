import {mkdir,writeFile} from 'node:fs/promises';
import {z} from 'zod';
import {rpcOperations,RpcResponse} from '@vela/device/protocol';
import {runtimeProtocolVersion} from '@vela/device/protocol';
import {
  CaseManifest, CaseBundle, RequirementVersion, RequirementCoverageBinding,
  SuiteSnapshot, ExecutionApplicability, CheckInstance, CheckGroupInstance, ActionScopeInstance, EvidenceProvenance, ExecutionDiagnostic, ExpectedCaseChecks, CheckResult, CaseResult, EvidenceRef, UICondition, UIConditionProof, UISnapshotArtifact, AttemptFact, FactReceipt, TraceRevisionRef, PublicationRef, AssetValidation,
  StrategyRegistration, ExecutionGraphRegistration, GoalDecision, TraceDataPolicy, TraceText, TraceGuards, TraceGuardPolicy, TraceAction, TraceStep, TraceCompatibility, TraceIdentity, TraceRevision, TraceCandidateRef,
} from '@vela/wright';
import {
  RunStartRequest, RunGetRequest, RunCancelRequest, RunAccepted, RunRecord,
  FreezeSuiteRequest, AssetImportRequest, AssetValidateRequest, AssetValidateResponse, AssetShowResponse, RequirementImportRequest, AttemptActivationRequest,
  AppendAttemptFactRequest, AppendAttemptFactResponse, CommandProjectionInput, CommandOutcome,
} from '../dist/application/contracts.js';
import {ProxyRule} from '../dist/traffic/managed-proxy.js';
const directory=new URL('../packages/contracts/',import.meta.url);
await mkdir(directory,{recursive:true});
const schema={$schema:'https://json-schema.org/draft/2020-12/schema',title:`Vela Device Protocol v${runtimeProtocolVersion}`,oneOf:Object.entries(rpcOperations).map(([method,operation])=>({type:'object',additionalProperties:false,required:['jsonrpc','id','method',...(operation.schema.safeParse({}).success?[]:['params'])],properties:{jsonrpc:{const:'2.0'},id:{anyOf:[{type:'string',minLength:1,maxLength:160},{type:'integer',minimum:-9007199254740991,maximum:9007199254740991},{type:'null'}]},method:{const:method},params:z.toJSONSchema(operation.schema,{io:'input'})}}))};
await writeFile(new URL('device-protocol.schema.json',directory),JSON.stringify(schema,null,2)+'\n');
await writeFile(new URL('device-response.schema.json',directory),JSON.stringify(z.toJSONSchema(RpcResponse),null,2)+'\n');
for(const [name,contract] of [['proxy-rule',ProxyRule]])await writeFile(new URL(name+'.schema.json',directory),JSON.stringify(z.toJSONSchema(contract,{io:'input'}),null,2)+'\n');
// Generate public data contracts from their sole TypeScript/Zod source.
for (const [name, contract] of [
  ['case-manifest', CaseManifest], ['case-bundle', CaseBundle],
  ['requirement-version', RequirementVersion], ['requirement-coverage-binding', RequirementCoverageBinding],
  ['suite-snapshot', SuiteSnapshot], ['execution-applicability', ExecutionApplicability],
  ['check-group-instance', CheckGroupInstance], ['action-scope-instance', ActionScopeInstance],
  ['evidence-provenance', EvidenceProvenance], ['execution-diagnostic', ExecutionDiagnostic],
  ['check-instance', CheckInstance], ['expected-case-checks', ExpectedCaseChecks], ['check-result', CheckResult],
  ['case-result', CaseResult], ['evidence-ref', EvidenceRef], ['asset-validation', AssetValidation],
  ['ui-condition', UICondition], ['ui-condition-proof', UIConditionProof], ['ui-snapshot-artifact', UISnapshotArtifact],
  ['attempt-fact', AttemptFact], ['fact-receipt', FactReceipt],
  ['trace-revision-ref', TraceRevisionRef], ['publication-ref', PublicationRef],
  ['strategy-registration', StrategyRegistration], ['execution-graph-registration', ExecutionGraphRegistration], ['goal-decision', GoalDecision],
  ['trace-data-policy', TraceDataPolicy], ['trace-text', TraceText], ['trace-guards', TraceGuards], ['trace-guard-policy', TraceGuardPolicy], ['trace-action', TraceAction], ['trace-step', TraceStep],
  ['trace-compatibility', TraceCompatibility], ['trace-identity', TraceIdentity], ['trace-revision', TraceRevision], ['trace-candidate-ref', TraceCandidateRef],
  ['application-run-start', RunStartRequest], ['application-run-get', RunGetRequest],
  ['application-run-cancel', RunCancelRequest], ['application-run-accepted', RunAccepted],
  ['application-run-record', RunRecord], ['application-freeze-suite', FreezeSuiteRequest],
  ['application-asset-import', AssetImportRequest], ['application-requirement-import', RequirementImportRequest],
  ['application-asset-validate-request', AssetValidateRequest], ['application-asset-validate-response', AssetValidateResponse],
  ['application-asset-show-response', AssetShowResponse],
  ['application-attempt-activation', AttemptActivationRequest],
  ['application-fact-append-request', AppendAttemptFactRequest], ['application-fact-append-response', AppendAttemptFactResponse],
  ['application-command-projection', CommandProjectionInput], ['application-command-outcome', CommandOutcome],
]) {
  const schema = z.toJSONSchema(contract, { io: 'input' });
  schema.title = `Vela ${name} (schemaVersion 2)`;
  await writeFile(new URL(name + '.schema.json', directory), JSON.stringify(schema, null, 2) + '\n');
}
