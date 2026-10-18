import {
  ProjectSchema,
  ProjectInputSchema,
  ScenarioSchema,
  type Project,
  type Scenario,
  type TestPlan
} from '@vilox/wright';
import {replayProfileFromTrace, AgentTraceSchema} from '@vilox/wright';
import {readSource} from '../intake.js';
import {bytesHash, id, digest} from '../store.js';
import {validateScenario} from '@vilox/wright';
import {createScenario} from '@vilox/wright';
import {parseMockJson} from '../mock-intake.js';
import {z} from 'zod';
import path from 'node:path';
import type {ServiceContext} from './context.js';

export class ProjectCatalog {
  constructor(private readonly context: ServiceContext) {}

  readonly methods = [
    'project.save',
    'project.get',
    'project.list',
    'source.import',
    'source.list',
    'replay.profile.list',
    'replay.profile.get',
    'scenario.save',
    'scenario.revise',
    'scenario.get',
    'scenario.list',
    'scenario.import'
  ] as const;

  async reviseScenario(input: unknown) {
    const value = z
      .object({id: z.string().min(1), baseHash: z.string().min(1), scenario: ScenarioSchema})
      .strict()
      .parse(input);
    const base = ScenarioSchema.parse(await this.context.store.get('scenarios', value.id));
    if (base.hash !== value.baseHash)
      throw new Error('The selected Scenario identity changed; reload before saving a revision');
    if (
      value.scenario.id !== base.id ||
      value.scenario.projectId !== base.projectId ||
      value.scenario.baselineHash !== base.baselineHash
    )
      throw new Error('A Scenario revision must retain its original project and baseline identity');
    const {projectId, baselineHash, rules, patches, caseIds, strictHosts} = value.scenario;
    const scenario = ScenarioSchema.parse({
      ...value.scenario,
      id: id('scene'),
      createdAt: new Date().toISOString(),
      hash: digest({projectId, baselineHash, rules, patches, caseIds, strictHosts})
    });
    await this.validateOwnedScenario(scenario);
    await this.context.store.put('scenarios', scenario.id, scenario, true);
    await this.context.store.put(
      'scenario-revisions',
      scenario.id,
      {
        id: scenario.id,
        previousId: base.id,
        previousHash: base.hash,
        hash: scenario.hash,
        createdAt: scenario.createdAt
      },
      true
    );
    return scenario;
  }

  async project(idValue: unknown) {
    return ProjectSchema.parse(
      await this.context.store.get<Project>('projects', z.string().min(1).parse(idValue))
    );
  }

  async saveProject(input: unknown) {
    const value = ProjectSchema.parse({
      ...ProjectInputSchema.parse(input),
      updatedAt: new Date().toISOString()
    });
    this.context.profiles.profileFor(value.profileId).validateProject(value);
    await this.context.store.put('projects', value.id, value);
    return value;
  }

  async importSource(filePath: string) {
    const source = await readSource(path.resolve(filePath));
    const sourceId = id('source');
    const images: Record<string, string> = {},
      published = new Map<string, string>();
    for (const [name, encoded] of Object.entries(source.images)) {
      const bytes = Buffer.from(encoded, 'base64'),
        extension = path.extname(name).toLowerCase();
      if (!['.png', '.jpg', '.jpeg', '.webp'].includes(extension))
        throw new Error(`Unsupported source image: ${name}`);
      const key = `${bytesHash(bytes)}${extension}`;
      let artifact = published.get(key);
      if (!artifact) {
        artifact = await this.context.store.blob(sourceId, `image-${key}`, bytes);
        published.set(key, artifact);
      }
      images[name] = artifact;
    }
    await this.context.store.put('sources', sourceId, {...source, images}, true);
    return {
      sourceId,
      name: source.name,
      hash: source.hash,
      topicCount: source.topics.length,
      imageCount: Object.keys(source.images).length
    };
  }

  async validateOwnedScenario(scenario: Scenario) {
    validateScenario(scenario);
    const project = await this.project(scenario.projectId);
    this.context.profiles.profileFor(project.profileId).validateScenario(scenario);
    return scenario;
  }

  async replayProfiles() {
    const indexes = await this.context.store.list<any>('agent-trace-indexes'),
      profiles = [];
    for (const index of indexes) {
      try {
        const trace = AgentTraceSchema.parse(await this.context.store.get('action-traces', index.traceId));
        const plan = (await this.context.store.list<TestPlan>('test-plans')).find(
          (candidate) =>
            candidate.projectId === trace.projectId &&
            candidate.cases.some((testCase) => testCase.id === trace.caseId)
        );
        profiles.push(
          replayProfileFromTrace(trace, plan ? {projectId: plan.projectId, project: plan.project} : undefined)
        );
      } catch {
        /* invalid historical traces remain visible only in raw evidence */
      }
    }
    return profiles;
  }

  async replayProfile(input: unknown) {
    const value = z
      .object({id: z.string().min(1)})
      .strict()
      .parse(input);
    const trace = AgentTraceSchema.parse(await this.context.store.get('action-traces', value.id));
    const plan = (await this.context.store.list<TestPlan>('test-plans')).find(
      (candidate) =>
        candidate.projectId === trace.projectId &&
        candidate.cases.some((testCase) => testCase.id === trace.caseId)
    );
    if (!plan) throw new Error('No frozen plan owns this replay trace');
    return replayProfileFromTrace(trace, {projectId: plan.projectId, project: plan.project});
  }

  async handle(method: string, input: unknown = {}): Promise<unknown> {
    switch (method) {
      case 'project.save':
        return this.saveProject(input);
      case 'project.get':
        return this.project((input as {id?: unknown})?.id);
      case 'project.list':
        return ProjectSchema.array().parse(await this.context.store.list<unknown>('projects'));
      case 'source.import': {
        const value = z
          .object({path: z.string().min(1)})
          .strict()
          .parse(input);
        return this.importSource(value.path);
      }
      case 'source.list':
        return (await this.context.store.keys('sources')).map((sourceId) => ({sourceId}));
      case 'replay.profile.list':
        return this.replayProfiles();
      case 'replay.profile.get':
        return this.replayProfile(input);
      case 'scenario.save': {
        const scenario = ScenarioSchema.parse(input);
        await this.validateOwnedScenario(scenario);
        await this.context.store.put('scenarios', scenario.id, scenario, true);
        return scenario;
      }
      case 'scenario.revise':
        return this.reviseScenario(input);
      case 'scenario.get':
        return this.context.store.get('scenarios', z.object({id: z.string()}).parse(input).id);
      case 'scenario.list':
        return this.context.store.list<Scenario>('scenarios');
      case 'scenario.import': {
        const value = z
          .object({
            projectId: z.string(),
            name: z.string().min(1),
            text: z.string(),
            caseIds: z.array(z.string()).min(1)
          })
          .strict()
          .parse(input);
        const project = await this.project(value.projectId);
        const parsed = parseMockJson(value.text);
        if (parsed.kind !== 'rules')
          throw new Error('Scenario import requires explicit host/path rules, not an unbound response body');
        const scenario = createScenario(value.projectId, value.name, parsed.rules, [], value.caseIds);
        this.context.profiles.profileFor(project.profileId).validateScenario(scenario);
        await this.context.store.put('scenarios', scenario.id, scenario, true);
        return scenario;
      }
      default:
        throw new Error('Unknown catalog operation ' + method);
    }
  }
}
