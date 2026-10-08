import type {TrafficProvider} from './runtime-ports.js';
import type {NetworkObservation} from './contracts.js';

/** Network assertions see only evidence first observed during the current case. */
export class CaseTrafficScope implements TrafficProvider {
  private flows=new Set<string>();
  private failures=new Map<string,number>();
  private droppedFlows=0;
  private droppedFailures=0;
  constructor(private readonly source:TrafficProvider){}
  start(){return this.source.start();}
  close(){return this.source.close();}
  async beginCase(){
    const value=await this.source.snapshot();this.flows=new Set(value.flows.map(flow=>flow.id));
    this.failures=new Map((value.interceptionFailures??[]).map(failure=>[failure.id,failure.count]));
    this.droppedFlows=value.droppedFlows;this.droppedFailures=value.droppedInterceptionFailures??0;
  }
  async snapshot():Promise<NetworkObservation>{
    const value=await this.source.snapshot();
    const interceptionFailures=value.interceptionFailures?.flatMap(failure=>{const count=failure.count-(this.failures.get(failure.id)??0);return count>0?[{...failure,count}]:[];});
    return{...value,flows:value.flows.filter(flow=>!this.flows.has(flow.id)),droppedFlows:Math.max(0,value.droppedFlows-this.droppedFlows),...(interceptionFailures?{interceptionFailures}:{}),droppedInterceptionFailures:Math.max(0,(value.droppedInterceptionFailures??0)-this.droppedFailures)};
  }
}
