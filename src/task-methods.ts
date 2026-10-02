/** The advertised phase tools and server-side method boundary share this catalog.
 * This is only the method boundary; task state, ownership and inputs are checked
 * separately for every server call. Never infer run permission for an unknown kind. */
const common=['contracts','state','host.task','host.complete'];
const source=['seed.read','protocol.describe','sample.read','source.read','source.image','context.contract','context.route','context.knowledge','research.snapshot','research.search','research.read'];
const device=['session.logs','session.logs.cancel','devices','session.observe','session.act','session.batch','session.webview','session.files','session.files.mutate','session.files.pending','session.files.outcome','session.files.ack','session.files.prepare','session.files.release','session.files.source.begin','session.files.source.write','session.files.source.seal','session.files.source.status','session.files.source.remove','session.files.push','session.files.push.pending','session.files.push.outcome','session.files.push.ack','session.files.push.cleanup','session.files.push.cancel','session.files.pull','session.files.pull.pending','session.files.pull.outcome','session.files.pull.ack','session.files.pull.chunk','session.files.pull.remove','session.files.pull.cancel','session.recover','session.finish','session.cancel','run.cancel','run.get','run.image','run.inspector','run.preview','run.metrics','run.summary','run.traffic','run.traffic.page','run.ad-exposure','run.feed-ad-exposure','run.flow'];
const phases={
 analyze:[...source,'research.save','input.fields'],
 plan:[...source,'suite.import','input.fields'],
 variants:[...source,'scenario.seed','scenario.sample','scenario.create','scenario.underplayer','scenario.feed_ad','scenario.story_ad','scenario.placement','scenario.splash','fixture.list','fixture.read','baseline.from_flow','baseline.read','run.traffic.page','run.ad-exposure','run.feed-ad-exposure','run.flow','input.fields','input.variants'],
 discover:['source.read','source.image','session.start',...device],
 run:['source.read','source.image','session.case','session.check',...device],
};
export function taskMethods(kind:unknown):ReadonlySet<string>{
 if(typeof kind!=='string'||!Object.hasOwn(phases,kind))throw new Error('Unknown task kind; no tool permissions granted');
 return new Set([...common,...phases[kind as keyof typeof phases]]);
}
