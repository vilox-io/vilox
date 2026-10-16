import {BilibiliProfile,baselineFromFlow,importLocalBapis,listAdFixtures,readAdFixture,readBaseline,createPlacementScenario,createSplashScenario} from '@vilox/profile-bilibili';
import {ScenarioSchema,validateScenario,type Project,type Scenario} from '@vilox/wright';
import {z} from 'zod';
import type {ProductProfilePlugin} from './profiles.js';
import type {Store} from './store.js';
import {readTraffic} from './traffic.js';
import type {NetworkWorker} from './network.js';

export function createBilibiliProductPlugin(store:Store,createNetworkWorker:()=>NetworkWorker):ProductProfilePlugin{
  const profile=new BilibiliProfile();
  const project=async(id:unknown)=>{const value=await store.get<Project>('projects',z.string().min(1).parse(id));profile.validateProject(value);return value;};
  const save=async(scenario:Scenario)=>{validateScenario(scenario);profile.validateScenario(scenario);await store.put('scenarios',scenario.id,scenario,true);return scenario;};
  return{profile,operations:{
    'scenario.placement':async input=>{const value=z.record(z.string(),z.unknown()).parse(input) as any;await project(value.projectId);return save(createPlacementScenario(value));},
    'scenario.splash':async input=>{const value=z.record(z.string(),z.unknown()).parse(input) as any;await project(value.projectId);return save(createSplashScenario(value));},
    'fixture.list':async input=>{const value=z.object({projectId:z.string()}).strict().parse(input);return listAdFixtures(await project(value.projectId));},
    'fixture.read':async input=>{const value=z.object({projectId:z.string(),id:z.string(),kind:z.string(),index:z.number().int().nonnegative()}).strict().parse(input);return readAdFixture(await project(value.projectId),value.id,value.kind as any,value.index);},
    'baseline.create':async input=>{const value=z.object({projectId:z.string(),attemptId:z.string(),flowId:z.string()}).strict().parse(input);return baselineFromFlow(store,runId=>readTraffic(store,runId),await project(value.projectId),value.attemptId,value.flowId);},
    'baseline.read':async input=>{const value=z.object({projectId:z.string(),id:z.string(),field:z.string().default('')}).strict().parse(input);return readBaseline(store,await project(value.projectId),value.id,value.field);},
    'protocol.local-bapis':async input=>{const value=z.object({projectId:z.string(),sourceRoot:z.string().min(1)}).strict().parse(input);return importLocalBapis(store,await project(value.projectId),createNetworkWorker,value);},
  }};
}
