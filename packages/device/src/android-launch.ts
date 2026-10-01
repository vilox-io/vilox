/** Read-only WindowManager evidence; missing fields never prove launch readiness. */
export function androidLaunchWindowState(raw:string,appId:string):'ready'|'pending'|'unavailable'{
 const focus=/mCurrentFocus=Window\{(\S+)\s+(?:u\d+\s+)?([\w.]+)\//.exec(raw);
 const section=raw.split(/^WINDOW MANAGER WINDOWS \(dumpsys window windows\)\s*$/m)[1];
 if(!focus||!section)return'unavailable';
 if(focus[2]!==appId)return'pending';
 const windows=[...section.matchAll(/^[ \t]*Window #\d+ Window\{(\S+)[^\n]*\}:[ \t]*\n([\s\S]*?)(?=^[ \t]*Window #\d+ Window\{|^\S|$(?![\s\S]))/gm)];
 const owned=windows.filter(window=>new RegExp('\\bpackage='+appId.replaceAll('.','\\.')+'(?:\\s|$)').test(window[2]!));
 const focused=owned.find(window=>window[1]===focus[1]);
 if(!focused)return'unavailable';
 if(owned.some(window=>/mAnimationType=\S+|mEnterAnimationPending=true|mAnimatingExit=true/.test(window[2]!)))return'pending';
 const body=focused[2]!;
 return /mHasSurface=true\b/.test(body)&&/isReadyForDisplay\(\)=true\b/.test(body)&&/mDrawState=HAS_DRAWN\b/.test(body)&&/mEnterAnimationPending=false\b/.test(body)&&/^\s*isVisible=true\s*$/m.test(body)?'ready':'unavailable';
}
