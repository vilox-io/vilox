import {ActionRejectedError} from './errors.js';
export function androidScreenState(policy:string):{locked:boolean}{
 const values=[...policy.matchAll(/^\s*(?:showing|mIsShowing)=(true|false)\s*$/gm)].map(m=>m[1]);
 if(!values.length)throw new ActionRejectedError('无法确认手机解锁状态，请检查设备连接');
 return{locked:values.includes('true')};
}

/** Window type 2105 is OpenHarmony WINDOW_TYPE_INPUT_METHOD_FLOAT. */
export function harmonyKeyboardState(output:string){
 const lines=output.split(/\r?\n/),header=lines.findIndex(line=>/^WindowName\s+DisplayId\s+Pid\s+WinId\s+Type/.test(line)),end=lines.findIndex(line=>/^Focus window:\s*-?\d+\s*$/.test(line));
 const totals=[...output.matchAll(/^Total window num:\s*(\d+)\s*$/gm)],table=header<0||end<=header?[]:lines.slice(header+1,end).filter(line=>line.trim()&&!/^-+$/.test(line.trim()));
 const rows=table.map(line=>/^.*?\s+(\d+)\s+(\d+)\s+(\d+)\s+(\d+)\s+(\d+)\s+(\d+)\s+(-?\d+)\s+\d+\s+\[\s*(-?\d+)\s+(-?\d+)\s+(\d+)\s+(\d+)\s*\]/.exec(line));
 // SceneSessionManager counts its entire map, but omits null and inactive sessions
 // from the table. Validate every printed row and the completed dump, not map equality.
 if(!rows.length||rows.some(row=>!row)||totals.length!==1||Number(totals[0]![1])<rows.length||!/^Highlighted windows:.*$/m.test(lines.slice(end).join('\n'))||new Set(rows.map(row=>row?.[3])).size!==rows.length)throw new ActionRejectedError('Harmony window inventory is incomplete');
 const windows=rows.filter(row=>row![4]==='2105'&&Number(row![7])>=0&&Number(row![10])>0&&Number(row![11])>0);
 return{visible:windows.length>0,windowIds:windows.map(row=>Number(row![3])),source:'harmony-window-manager'};
}
