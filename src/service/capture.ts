import {RunSpecSchema, ScenarioSchema, type TestPlan} from '@vilox/wright';
import {id, digest} from '../store.js';
import {createScenario} from '@vilox/wright';
import {
  trafficReport,
  readTraffic,
  trafficFlowDetail,
  draftRuleFromFlow,
  dryRunTrafficDraft,
  TrafficDraftSchema,
  importHassanDrafts
} from '../traffic.js';
import {localProxyAddresses, ProxyAddressInputSchema} from '../network-address.js';
import {freezeNetworkSchema, verifyFrozenNetworkSchema} from '../network-schema.js';
import {protocolQuery} from '../protocol-query.js';
import {z} from 'zod';
import {
  proxyStatus,
  proxyStart,
  proxyStop,
  proxySelect,
  proxyEvidence,
  proxyConfigure,
  proxySetup,
  proxyChooseScene,
  ProxyConfigurationSchema
} from '../proxy-daemon.js';
import {buildCaptureWorkspace} from '../capture-workspace.js';
import type {ServiceContext} from './context.js';
import type {ProjectCatalog} from './catalog.js';

export class CaptureService {
  constructor(
    private readonly context: ServiceContext,
    private readonly catalog: ProjectCatalog
  ) {}

  readonly methods = [
    'run.traffic',
    'traffic.page',
    'traffic.flow',
    'traffic.draft',
    'traffic.draft.get',
    'traffic.draft.update',
    'traffic.dry-run',
    'traffic.activate',
    'traffic.import',
    'proxy.status',
    'proxy.workspace',
    'proxy.install',
    'proxy.setup',
    'proxy.start',
    'proxy.stop',
    'proxy.configure',
    'proxy.select',
    'proxy.scene',
    'proxy.evidence',
    'network.addresses',
    'protocol.describe'
  ] as const;

  async handle(method: string, input: unknown = {}): Promise<unknown> {
    switch (method) {
      case 'run.traffic': {
        const attemptId = z.object({id: z.string()}).parse(input).id;
        const attempt = await this.context.store.get<{specId: string}>('run-attempts', attemptId);
        const spec = RunSpecSchema.parse(await this.context.store.get('run-specs', attempt.specId));
        const plan = await this.context.store.get<TestPlan>('test-plans', spec.planId);
        if (plan.projectId !== spec.projectId)
          throw new Error('Traffic run and plan project identities differ');
        return trafficReport(
          this.context.store,
          attemptId,
          this.context.profiles.profileFor(plan.project.profileId)
        );
      }
      case 'traffic.page': {
        const value = z
          .object({
            runId: z.string().min(1),
            offset: z.number().int().nonnegative().default(0),
            limit: z.number().int().min(1).max(200).default(50),
            host: z.string().optional(),
            method: z.string().optional(),
            ruleId: z.string().optional()
          })
          .strict()
          .parse(input);
        const flows = await readTraffic(this.context.store, value.runId),
          filtered = flows.filter((flow) => {
            let host = '';
            try {
              host = new URL(flow.url).host;
            } catch {}
            return (
              (!value.host || host === value.host) &&
              (!value.method || flow.method === value.method) &&
              (!value.ruleId || flow.ruleId === value.ruleId)
            );
          });
        return {
          runId: value.runId,
          offset: value.offset,
          limit: value.limit,
          total: filtered.length,
          flows: filtered.slice(value.offset, value.offset + value.limit),
          hasMore: value.offset + value.limit < filtered.length
        };
      }
      case 'traffic.flow': {
        const value = z
          .object({runId: z.string().min(1), flowId: z.string().min(1)})
          .strict()
          .parse(input);
        return trafficFlowDetail(await readTraffic(this.context.store, value.runId), value.flowId);
      }
      case 'traffic.draft': {
        const value = z
          .object({
            runId: z.string().min(1),
            flowId: z.string().min(1),
            projectId: z.string().min(1),
            name: z.string().optional()
          })
          .strict()
          .parse(input);
        const attempt = await this.context.store.get<{specId: string}>('run-attempts', value.runId);
        const spec = RunSpecSchema.parse(await this.context.store.get('run-specs', attempt.specId));
        if (spec.projectId !== value.projectId)
          throw new Error('The flow and draft project identities differ');
        const flow = trafficFlowDetail(await readTraffic(this.context.store, value.runId), value.flowId);
        const draft = TrafficDraftSchema.parse({
          ...draftRuleFromFlow(flow, value.projectId, value.runId, value.name),
          id: id('traffic_draft'),
          sourceFlowHash: digest(flow)
        });
        await this.context.store.put('traffic-drafts', draft.id, draft, true);
        return draft;
      }
      case 'traffic.draft.get':
        return TrafficDraftSchema.parse(
          await this.context.store.get(
            'traffic-drafts',
            z
              .object({id: z.string().min(1)})
              .strict()
              .parse(input).id
          )
        );
      case 'traffic.draft.update': {
        const value = z
          .object({id: z.string().min(1), rule: z.unknown()})
          .strict()
          .parse(input);
        const previous = TrafficDraftSchema.parse(await this.context.store.get('traffic-drafts', value.id));
        const updated = TrafficDraftSchema.parse({
          ...previous,
          id: id('traffic_draft'),
          previousDraftId: previous.id,
          rule: value.rule,
          status: 'draft',
          activationId: undefined,
          schemaStatus: 'unverified',
          updatedAt: new Date().toISOString()
        });
        await this.context.store.put('traffic-drafts', updated.id, updated, true);
        return updated;
      }
      case 'traffic.dry-run': {
        const value = z
          .object({id: z.string().min(1)})
          .strict()
          .parse(input);
        const draft = TrafficDraftSchema.parse(await this.context.store.get('traffic-drafts', value.id));
        const result = {
          ...dryRunTrafficDraft(draft),
          draftId: draft.id,
          ruleHash: digest(draft.rule),
          validation: 'rule-contract',
          nativeSchemaVerified: false
        };
        await this.context.store.put('traffic-draft-checks', draft.id, result, true);
        return result;
      }
      case 'traffic.activate': {
        const value = z
          .object({
            id: z.string().min(1),
            name: z.string().min(1).max(200),
            caseIds: z.array(z.string().min(1)).default([]),
            strictHosts: z.array(z.string()).default([])
          })
          .strict()
          .parse(input);
        const draft = TrafficDraftSchema.parse(await this.context.store.get('traffic-drafts', value.id));
        const checked = await this.context.store.get<{status: string; draftId: string; ruleHash: string}>(
          'traffic-draft-checks',
          draft.id
        );
        if (
          checked.status !== 'passed' ||
          checked.draftId !== draft.id ||
          checked.ruleHash !== digest(draft.rule) ||
          dryRunTrafficDraft(draft).status !== 'passed'
        )
          throw new Error('The exact Draft revision must pass rule validation before it becomes a Scenario');
        const scenario = createScenario(
          draft.projectId,
          value.name,
          [draft.rule],
          [],
          value.caseIds,
          value.strictHosts
        );
        await this.catalog.validateOwnedScenario(scenario);
        const activation = {
          id: id('traffic_activation'),
          draftId: draft.id,
          ruleHash: checked.ruleHash,
          scenarioId: scenario.id,
          sourceRunId: draft.sourceRunId,
          sourceFlowId: draft.sourceFlowId,
          ruleId: draft.rule.id,
          status: 'activated',
          scope: 'explicit-scenario',
          proxyApplied: false,
          createdAt: new Date().toISOString()
        };
        await this.context.store.put('scenarios', scenario.id, scenario, true);
        await this.context.store.put('traffic-activations', activation.id, activation, true);
        return {scenario, activation};
      }
      case 'traffic.import': {
        const value = z
          .object({projectId: z.string().min(1), items: z.array(z.unknown()).min(1).max(500)})
          .strict()
          .parse(input);
        return {
          projectId: value.projectId,
          items: importHassanDrafts(value.items, value.projectId),
          activated: false
        };
      }
      case 'proxy.status':
        return proxyStatus(this.context.store.root);
      case 'proxy.workspace':
        return buildCaptureWorkspace(await proxyStatus(this.context.store.root));
      case 'proxy.install':
        await this.context.assertCurrentRuntime();
        return (await import('../proxy-install.js')).installProxyRuntime(this.context.store.root);
      case 'proxy.setup':
        return proxySetup(this.context.store.root, input);
      case 'proxy.start':
        await this.context.assertCurrentRuntime();
        return proxyStart(this.context.store.root);
      case 'proxy.stop':
        return proxyStop(this.context.store.root);
      case 'proxy.configure':
        return proxyConfigure(this.context.store.root, ProxyConfigurationSchema.parse(input));
      case 'proxy.select':
        return proxySelect(this.context.store.root, input);
      case 'proxy.scene': {
        const {scenarioId} = z.object({scenarioId: z.string()}).strict().parse(input),
          scenario = ScenarioSchema.parse(await this.context.store.get('scenarios', scenarioId)),
          project = await freezeNetworkSchema(
            this.context.store,
            await this.catalog.project(scenario.projectId),
            (runId, options) => this.context.createNetworkWorker(runId, options)
          );
        if (project.schemaPath)
          await verifyFrozenNetworkSchema(
            this.context.store,
            project.schemaPath,
            project.schemaSnapshot!.hash
          );
        return proxyChooseScene(
          this.context.store.root,
          scenario,
          project.profileId ?? 'core',
          project.schemaPath
        );
      }
      case 'proxy.evidence':
        return proxyEvidence(this.context.store.root, input);
      case 'network.addresses':
        return localProxyAddresses(ProxyAddressInputSchema.parse(input));
      case 'protocol.describe': {
        const value = z
          .object({
            projectId: z.string(),
            symbol: z.string().optional(),
            query: z.string().optional(),
            offset: z.number().optional(),
            limit: z.number().optional()
          })
          .strict()
          .parse(input);
        return protocolQuery(this.context.store, await this.catalog.project(value.projectId), value);
      }
      default:
        throw new Error('Unknown capture operation ' + method);
    }
  }
}
