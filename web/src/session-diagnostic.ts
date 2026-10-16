/** Browser projection of a validated session summary; old reports have none. */
export function sessionDiagnostic(row:{data:unknown}){
 if(!row.data||typeof row.data!=='object')return;
 const value=(row.data as Record<string,unknown>).session;
 if(!value||typeof value!=='object')return;
 const s=value as Record<string,unknown>,t=s.timings as Record<string,unknown>|undefined;
 if(s.schema!=='vilox-observation-session-v1'||typeof s.id!=='string'||!s.id||typeof s.observationId!=='string'||!s.observationId||!['captured','partial'].includes(s.status as string)||s.acquisitions!==1||!Number.isInteger(s.recognitions)||Number(s.recognitions)<0||Number(s.recognitions)>4||!Number.isInteger(s.reusedConfigs)||Number(s.reusedConfigs)<0||Number(s.reusedConfigs)>3||!t||typeof t!=='object')return;
 for(const key of ['acquisitionMs','screenTextMs','totalMs'])if(typeof t[key]!=='number'||!Number.isFinite(t[key])||Number(t[key])<0)return;
 if(Number(t.acquisitionMs)+Number(t.screenTextMs)>Number(t.totalMs)+.001)return;
 return{status:s.status==='captured'?'已采集':'部分证据',recognitions:Number(s.recognitions),reusedConfigs:Number(s.reusedConfigs),acquisitionMs:Number(t.acquisitionMs),screenTextMs:Number(t.screenTextMs)};
}
