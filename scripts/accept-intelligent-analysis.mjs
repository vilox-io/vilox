import {startServer} from '../dist/server.js';import {writeFile,mkdir} from 'node:fs/promises';import path from 'node:path';
const label=process.env.MTEST_ACCEPTANCE_LABEL??'intelligent-oops';if(!/^[a-z0-9-]+$/.test(label))throw Error('Invalid acceptance label');
const root=path.resolve('artifacts/'+label+'-home');await mkdir(root,{recursive:true});
const app=await startServer(root);let mission;
try{
 await app.service.call('project.save',{id:'bilibili-iaa-oops',name:'视频样式 NA · OOPS 接入验收',appId:'tv.danmaku.bili',repositoryPath:'/Users/aeatho/Android/AndroidStudioProjects/kntr',contextProvider:'kntr-oops',context:'本次为产品新流程的真实分析验收。仅进行需求和代码分析、用例设计；不选择设备、不操作手机。需求决定预期；代码用于分析影响与测试数据依赖。'});
 const source=await app.service.call('source.import',{path:'/Users/aeatho/Downloads/视频样式NA.xmind'});
 mission=await app.service.call('mission.start',{projectId:'bilibili-iaa-oops',request:'依据视频样式NA.xmind中 Android 广告视频样式的需求，结合 KNTR 本地源码，设计正常、边界、异常或状态切换测试。优先六个原子化代表性测试，不要求用户预写 Mock。每例只验证少量明确要求；不把全局问题或未来设备条件复制为每例阻塞。明确哪些字段需要从实测响应构造变体。未覆盖的功能要求标为 deferred，不能把当前实现当作验收标准。本次只分析与设计，没有选定设备。',sourceIds:[source.sourceId],autoData:true,captureNetwork:true,maxCases:6,authorizeTaskTools:true});
 console.log(JSON.stringify({missionId:mission.id,root,sourceTopics:source.topics.length}));await writeFile('artifacts/'+label+'-running.json',JSON.stringify({missionId:mission.id,root},null,2));
 await app.service.missions.wait(mission.id);const result=await app.service.store.get('missions',mission.id);await writeFile('artifacts/'+label+'-result.json',JSON.stringify(result,null,2));console.log(JSON.stringify({status:result.status,stage:result.stage,summary:result.summary,analysisId:result.analysisId,suiteId:result.suiteId,taskIds:result.taskIds}));
}finally{await app.close();}
