import {z} from '@vilox/wright';
import {ArtifactPathSchema} from './artifact-path.js';

export const EvidenceHashSchema=z.string().regex(/^[a-f0-9]{64}$/);
export const FrozenSchemaIdentitySchema=z.object({source:ArtifactPathSchema,sha256:EvidenceHashSchema}).strict();
interface RecordedEvidence {
 evidence:{screenshots:Record<string,{path:string;sha256:string}>};
 rows:{type:string;data:unknown}[];
 spec:{projectSnapshot?:{schemaPath?:string;schemaSnapshot?:{hash:string}}};
 frozenSchema?:z.infer<typeof FrozenSchemaIdentitySchema>;
}

/** Recorded references are integrity commitments, even when they originate in
 * an earlier owned baseline. They do not authenticate an unsigned report. */
export function recordedEvidenceHashes(trace:RecordedEvidence){
 const hashes=new Map<string,string>();
 const add=(source:string,sha256:string)=>{ArtifactPathSchema.parse(source);EvidenceHashSchema.parse(sha256);const previous=hashes.get(source);if(previous&&previous!==sha256)throw Error('Conflicting recorded evidence hashes');hashes.set(source,sha256);};
 for(const image of Object.values(trace.evidence.screenshots))add(image.path,image.sha256);
 for(const row of trace.rows)if(row.type==='screenshot_comparison'){
  if(!row.data||typeof row.data!=='object'||Array.isArray(row.data))throw Error('Screenshot comparison has no recorded reference object');
  const data=row.data as Record<string,unknown>;
  for(const key of ['baseline','actual','diff']){
   const source=data[key],sha256=data[key+'Hash'];
   if(source===undefined&&sha256===undefined)continue;
   if(typeof source!=='string'||typeof sha256!=='string')throw Error('Screenshot comparison has an incomplete reference identity: '+key);
   add(source,sha256);
  }
 }
 if(trace.spec.projectSnapshot?.schemaPath){
  const snapshot=trace.spec.projectSnapshot.schemaSnapshot;
  if(!snapshot||!trace.frozenSchema)throw Error('Export has no frozen network schema identity');
  const identity=FrozenSchemaIdentitySchema.parse(trace.frozenSchema);
  if(identity.sha256!==snapshot.hash)throw Error('Exported network schema identity differs from the pinned compiled graph');
  add(identity.source,identity.sha256);
 }else if(trace.frozenSchema)throw Error('Export declares a frozen network schema without a configured schema path');
 return hashes;
}

export function expectedEvidenceHashes(trace:RecordedEvidence&{artifacts:string[]}){
 const hashes=recordedEvidenceHashes(trace),members=new Set(ArtifactPathSchema.array().parse(trace.artifacts));
 for(const source of hashes.keys())if(!members.has(source))throw Error(source===trace.frozenSchema?.source?'Frozen network schema artifact is missing from the export':'Recorded evidence artifact is missing from the export: '+source);
 return hashes;
}
