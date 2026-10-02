import {execFile} from 'node:child_process';
import {access} from 'node:fs/promises';
import {promisify} from 'node:util';

const exec=promisify(execFile);
const pluginId='ad-cyborg-oops@personal';

export async function codexExecutable(){
  if(process.env.MTEST_CODEX_PATH)return process.env.MTEST_CODEX_PATH;
  for(const candidate of ['/opt/homebrew/bin/codex','/usr/local/bin/codex']){
    try{await access(candidate);return candidate;}catch{}
  }
  return 'codex';
}

function unavailable(message){
  const error=new Error(`Vela 需要已安装并启用的 OOPS (${pluginId})。${message}`);
  error.code='VELA_OOPS_REQUIRED';
  return error;
}

// Query the selected host's installed inventory, never a Marketplace source/cache path.
// This is installation readiness, not proof that a workflow was invoked or completed.
export async function requireOops({host=process.env.VELA_OOPS_HOST??'codex'}={}){
  if(!['codex','claude'].includes(host))throw unavailable('VELA_OOPS_HOST 仅支持 codex 或 claude。');
  const executable=host==='codex'?await codexExecutable():process.env.VELA_CLAUDE_PATH??'claude';
  let inventory;
  try{
    const {stdout}=await exec(executable,['plugin','list','--json'],{timeout:10000,maxBuffer:4*1024*1024,encoding:'utf8',windowsHide:true});
    inventory=JSON.parse(stdout);
  }catch{
    // Host output may contain private configuration. Do not include it in the error.
    throw unavailable(`无法读取 ${host} 的插件状态；请检查该宿主命令和插件安装后重试。`);
  }
  const entries=host==='codex'?inventory?.installed:inventory;
  if(!Array.isArray(entries))throw unavailable(`${host} 返回了不支持的插件状态格式。`);
  const matches=entries.filter(entry=>entry&&(host==='codex'?entry.pluginId:entry.id)===pluginId);
  if(matches.length!==1)throw unavailable(`请在当前 ${host} 环境安装 OOPS，并确认只有一个有效安装。`);
  const entry=matches[0];
  if((host==='codex'&&entry.installed!==true)||entry.enabled!==true)throw unavailable(`请在当前 ${host} 环境启用 OOPS。`);
  if((entry.errors!==undefined&&(!Array.isArray(entry.errors)||entry.errors.length>0))||typeof entry.version!=='string'||!entry.version.trim()){
    throw unavailable(`${host} 的 OOPS 安装状态异常；请修复安装后重试。`);
  }
  return{host,pluginId,version:entry.version};
}
