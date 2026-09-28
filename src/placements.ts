import {placementRecipes} from './placement-contracts.js';
/** Product-owned advertising taxonomy. Legacy scripts are reference material, never a runtime dependency. */
export interface Placement {
 id:string; name:string; kind:'placement'|'journey'; platforms:('android'|'ios'|'android_hd')[];
 transport:'http_json'|'grpc_pb'|'mixed'|'web'; entry:string[]; referenceFiles:string[];
 data:'typed_adapter'|'protocol_patch'|'contract_needed';dataScope?:string;dataPlatforms?:('android'|'ios'|'android_hd')[]; evidence:string[]; description:string;
}

export const placementCatalogVersion='2026-09-26';
export const legacyReference={repository:'gradation_air',revision:'ca0208e54ebe1e4f87f26ab9bf30e8aba08a95c7',method:'Static AST inspection of test_* definitions; no pytest/Appium execution',definitions:{android:815,ios:809,androidHd:49,androidUi:250,iosUi:215}};
const both:Placement['platforms']=['android','ios'];
const all:Placement['platforms']=['android','ios','android_hd'];
export const placements:Placement[]=[
 {id:'home_feed',name:'天马首页',kind:'placement',platforms:all,transport:'http_json',entry:['GET app.bilibili.com/x/v2/feed/index'],referenceFiles:['test_feed'],data:'typed_adapter',evidence:['卡面','wise 展点','点击与目标页'],description:'首页推荐流卡位；冷启、刷新和翻页需分开匹配请求。'},
 {id:'splash',name:'开屏广告',kind:'placement',platforms:all,transport:'http_json',entry:['app.bilibili.com/x/v2/splash/list','app.bilibili.com/x/v2/splash/show'],referenceFiles:['test_splash'],data:'contract_needed',evidence:['缓存与生效时间','展示时长','wise/UI 展点','跳转'],description:'list/show 与本地缓存共同决定实际展示，不能只替换一个响应。'},
 {id:'topview',name:'TopView',kind:'placement',platforms:both,transport:'http_json',entry:['app.bilibili.com/x/v2/splash/list','app.bilibili.com/x/v2/splash/show'],referenceFiles:['test_splash'],data:'contract_needed',evidence:['素材与播放','展示','跳转'],description:'与开屏共享接口，但卡型、生命周期和验收独立。'},
 {id:'under_player',name:'播放页框下',kind:'placement',platforms:all,transport:'grpc_pb',entry:['bilibili.app.viewunite.v1.View/View'],referenceFiles:['test_viewunite'],data:'typed_adapter',evidence:['框下 UI','View 字段','wise/UI 埋点'],description:'sourceContentItem 与 cmUnderPlayer 是两条不同的端上契约。'},
 {id:'pause_ad',name:'播放暂停广告',kind:'placement',platforms:both,transport:'grpc_pb',entry:['bilibili.app.viewunite.v1.View/PlayPause'],referenceFiles:['test_viewunite_pause'],data:'contract_needed',evidence:['暂停状态','卡面','展点与点击'],description:'由暂停请求和播放状态共同触发，必须验证生命周期。'},
 {id:'end_page',name:'播放结束页',kind:'placement',platforms:both,transport:'grpc_pb',entry:['bilibili.app.viewunite.v1.View/ViewEndPage'],referenceFiles:['test_viewunite'],data:'contract_needed',evidence:['结束状态','卡面','展点与点击'],description:'与普通框下不同的请求、容器和触发时间。'},
 {id:'video_dm',name:'播放页弹幕广告',kind:'placement',platforms:both,transport:'mixed',entry:['api.bilibili.com/x/v2/dm/ad','bilibili.app.viewunite.v1.View/View'],referenceFiles:['test_viewunite'],data:'contract_needed',evidence:['弹幕轨道','时间点','展点与点击'],description:'广告可能来自独立弹幕接口，单张静态截图不足以验时间窗口。'},
 {id:'search',name:'搜索结果',kind:'placement',platforms:all,transport:'grpc_pb',entry:['bilibili.polymer.app.search.v1.Search/SearchAll'],referenceFiles:['test_search_result'],data:'contract_needed',evidence:['结果位置','卡型','wise/UI 埋点','点击'],description:'PB item 内的 cm.jsonStr 与网关结果字段需要分别核对。'},
 {id:'story',name:'Story 流',kind:'placement',platforms:both,transport:'mixed',entry:['app.bilibili.com/x/v2/feed/index/story','bilibili.app.story.v1.Story/Rerank'],referenceFiles:['test_story'],data:'typed_adapter',evidence:['滑动曝光','播放状态','按钮','wise/UI 埋点'],description:'主流 pull 请求可注入；优选/子卡见各自范围，重排与完整展点仍需另行验证。'},
 {id:'story_selection',name:'Story 优选',kind:'placement',platforms:both,transport:'http_json',entry:['app.bilibili.com/x/v2/feed/index/story'],referenceFiles:['test_story_selection'],data:'contract_needed',evidence:['优选卡展示','点击','上报'],description:'复用 Story 主流入口，但场景入口与卡面不同。'},
 {id:'story_subcard',name:'Story 子卡',kind:'placement',platforms:both,transport:'http_json',entry:['app.bilibili.com/x/v2/feed/index/story','app.bilibili.com/x/v2/feed/index/story/cart'],referenceFiles:['test_story_subcard'],data:'contract_needed',evidence:['子卡切换','点击','上报'],description:'主卡、子卡及 cart 请求需要同一任务关联。'},
 {id:'dynamic',name:'动态',kind:'placement',platforms:both,transport:'grpc_pb',entry:['bilibili.app.dynamic.v2.Dynamic/DynAll'],referenceFiles:['test_dynamic'],data:'contract_needed',evidence:['动态卡面','字段映射','展点与点击'],description:'广告在 dynamicList.list[].extend.sourceContent 中，不能用天马结构注入。'},
 {id:'comment',name:'评论区',kind:'placement',platforms:both,transport:'grpc_pb',entry:['bilibili.main.community.reply.v1.Reply/MainList'],referenceFiles:['test_reply','test_comment_goods'],data:'contract_needed',evidence:['评论位展示','互动','wise/UI 埋点'],description:'评论广告、商品卡和普通评论共用响应，注入需保护其他回复。'},
 {id:'popular',name:'热门',kind:'placement',platforms:all,transport:'grpc_pb',entry:['bilibili.app.show.v1.Popular/Index'],referenceFiles:['test_popular'],data:'contract_needed',evidence:['卡面','列表位置','展点'],description:'热门列表的 PB item 结构与天马不同。'},
 {id:'personal_space',name:'个人空间',kind:'placement',platforms:both,transport:'http_json',entry:['app.bilibili.com/x/v2/space'],referenceFiles:['test_personal_space'],data:'contract_needed',evidence:['橱窗','点击','埋点'],description:'广告在空间响应的独立 source content 容器。'},
 {id:'live_tab',name:'直播 Tab',kind:'placement',platforms:both,transport:'mixed',entry:['api.live.bilibili.com/xlive/app-interface/v2/index/feed','api.live.bilibili.com/xlive/app-room/v1/index/getInfoByRoom'],referenceFiles:['test_live_tab'],data:'contract_needed',evidence:['直播入口','房间状态','展点与点击'],description:'首页导流卡与直播房间信息是跨接口状态链。'},
 {id:'pgc_page',name:'PGC 页面',kind:'placement',platforms:both,transport:'http_json',entry:['api.bilibili.com/pgc/page?name=…'],referenceFiles:['test_pgcpage'],data:'contract_needed',evidence:['模块位置','卡面','点击'],description:'广告在页面模块 item.source_content 中。'},
 {id:'mini_game',name:'小游戏',kind:'journey',platforms:both,transport:'http_json',entry:['cm.bilibili.com/bce/sunspot/facade/public/api/mini_game/search'],referenceFiles:['test_biligame'],data:'contract_needed',evidence:['广告入口','游戏信息','安装/唤起','上报'],description:'既可能是广告落地能力，也有独立游戏搜索/过期接口。'},
 {id:'mini_app',name:'小程序',kind:'journey',platforms:both,transport:'mixed',entry:['app.bilibili.com/x/v2/feed/index','cm.bilibili.com/mgk/api/open_api/v1/form_data/phone'],referenceFiles:['test_miniapp'],data:'contract_needed',evidence:['原广告位','小程序跳转','表单/回跳','上报'],description:'应与来源广告位组合测试，不能只测落地页。'},
 {id:'h5',name:'H5 落地页',kind:'journey',platforms:both,transport:'web',entry:['app.bilibili.com/x/v2/feed/index','gaoneng.bilibili.com/tetris/page/'],referenceFiles:['test_h5','test_gaoneng_h5'],data:'contract_needed',evidence:['原广告位','WebView','交互','请求与上报'],description:'跳转、容器、参数宏和落地页请求需贯通。'},
 {id:'landing_site',name:'建站落地页',kind:'journey',platforms:both,transport:'web',entry:[],referenceFiles:['test_h5','test_gaoneng_h5'],data:'contract_needed',evidence:['原广告位','建站页面','组件交互','跳转与上报'],description:'截图中的建站归入广告点击后的落地旅程；具体请求契约尚需从实测和源码核实。'},
 {id:'business_h5',name:'经管号与商业 H5',kind:'journey',platforms:both,transport:'mixed',entry:['app.bilibili.com/x/v2/space','bilibili.ad.im.v1.BusinessChat/FetchMessage'],referenceFiles:['test_business_h5'],data:'contract_needed',evidence:['原广告位','主页/私信','请求','上报'],description:'涉及空间、评论或 IM，不可把消息发送当作默认测试动作。'},
 {id:'imax',name:'巨幕落地页',kind:'journey',platforms:both,transport:'mixed',entry:['app.bilibili.com/x/v2/feed/index','cm.bilibili.com/mgk/api/open_api/v1/landing_pages/'],referenceFiles:['test_imax_landingpage'],data:'contract_needed',evidence:['巨幕 UI','落地页','点击与上报'],description:'大卡展示与落地服务配置均需证据。'},
];

const recipeScopes:Record<string,string>={video_dm:'Android：已触发的 UGC 弹幕响应；不自动开启 View 门控',live_tab:'已捕获的 banner_v1 卡位；Android 渲染与房间链路待验',story_selection:'Android：主流中的优选模块',story_subcard:'Android：主流中的子卡模块；不含 cart 请求',pause_ad:'Android：ads.list；保留暂停栏',end_page:'Android：仅结束半屏 half.ads',comment:'Android：主列表 cm 位；不含商品预取',dynamic:'Android：完整动态卡位；不含转发嵌套',search:'Android：cm.jsonStr 与外层路由同步',popular:'Android：smallCoverV5 空位注入 95 型广告',personal_space:'Android：ad_source_content_v2',pgc_page:'Android：已有模块 item.source_content'};
for(const placement of placements)if(Object.hasOwn(placementRecipes,placement.id)){placement.data='protocol_patch';placement.dataScope=recipeScopes[placement.id];}

for(const placement of placements)if(['splash','topview'].includes(placement.id)){placement.data='protocol_patch';placement.dataScope='Android：图片/视频预加载与 show 配对；缓存和频控仍需设备证据';}

for(const placement of placements)if(placement.data!=='contract_needed')placement.dataPlatforms=['android'];

export function placementById(id:string){return placements.find(p=>p.id===id);}
