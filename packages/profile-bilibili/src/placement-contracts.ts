/** Endpoint and carrier contracts; data capability is not device acceptance. */
export const placementRecipes={
 video_dm:{host:'api.bilibili.com',path:'/x/v2/dm/ad',protocol:'json',scope:'observed UGC DM response only; View hasDanmu/cid gate must already request it',queryKeys:['aid','oid','type']},
 live_tab:{host:'api.live.bilibili.com',path:'/xlive/app-interface/v2/index/feed',protocol:'json',scope:'captured banner_v1 carrier only; excludes room, adstock and other layouts; Android rendering unverified',queryKeys:[]},
 story_selection:{host:'app.bilibili.com',path:'/x/v2/feed/index/story',protocol:'json',scope:'main-feed story_style_selection_module only',queryKeys:['pull','aid','cid']},
 story_subcard:{host:'app.bilibili.com',path:'/x/v2/feed/index/story',protocol:'json',scope:'main-feed subcard_module only; excludes cart service',queryKeys:['pull','aid','cid']},
 pause_ad:{host:'grpc.biliapi.net',path:'/bilibili.app.viewunite.v1.View/PlayPause',protocol:'grpc',scope:'ads.list; preserve pause bar',requestKeys:['/aid','/cid','/tabType'],requiredRequestKeys:['/aid','/cid']},
 end_page:{host:'grpc.biliapi.net',path:'/bilibili.app.viewunite.v1.View/ViewEndPage',protocol:'grpc',scope:'half.ads only; relates must be empty',requestKeys:['/aid','/bvid'],requiredRequestKeys:['/aid']},
 comment:{host:'grpc.biliapi.net',path:'/bilibili.main.community.reply.v1.Reply/MainList',protocol:'grpc',scope:'top-level cm.sourceContent only; excludes goodsPrefetchedCache',requestKeys:['/oid','/type','/mode','/pagination/offset'],requiredRequestKeys:['/oid','/type']},
 dynamic:{host:'grpc.biliapi.net',path:'/bilibili.app.dynamic.v2.Dynamic/DynAll',protocol:'grpc',scope:'one dynamicList.list item; excludes forwarded nested ads',requestKeys:['/page','/offset','/refreshType','/updateBaseline'],requiredRequestKeys:['/page','/refreshType']},
 search:{host:'grpc.biliapi.net',path:'/bilibili.polymer.app.search.v1.Search/SearchAll',protocol:'grpc',scope:'one item.cm.jsonStr; synchronize goto/linktype',requestKeys:['/keyword','/pagination/pageSize','/pagination/next'],requiredRequestKeys:['/keyword','/pagination/pageSize','/pagination/next']},
 popular:{host:'grpc.biliapi.net',path:'/bilibili.app.show.v1.Popular/Index',protocol:'grpc',scope:'one smallCoverV5 -> smallCoverV5Ad item',requestKeys:['/idx','/lastParam','/ver'],requiredRequestKeys:['/idx']},
 personal_space:{host:'app.bilibili.com',path:'/x/v2/space',protocol:'json',scope:'ad_source_content_v2; preserve other space data',queryKeys:['vmid']},
 pgc_page:{host:'api.bilibili.com',path:'/pgc/page',protocol:'json',scope:'one existing module item source_content; no module creation',queryKeys:['name']},
} as const;
export type RecipePlacement=keyof typeof placementRecipes;
