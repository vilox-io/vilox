export const token=new URLSearchParams(location.hash.slice(1)).get('token')||sessionStorage.getItem('mtest-token')||'';
if(token){sessionStorage.setItem('mtest-token',token);history.replaceState(null,'',location.pathname+location.search);}
export async function api(method:string,input:unknown={}){const r=await fetch('/api/call',{method:'POST',headers:{Authorization:'Bearer '+token,'Content-Type':'application/json'},body:JSON.stringify({method,input})});const data=await r.json();if(!r.ok)throw new Error(data.error||'请求失败');return data;}
export async function upload(file:File){const bytes=new Uint8Array(await file.arrayBuffer());let raw='';for(const b of bytes)raw+=String.fromCharCode(b);return api('source.import',{name:file.name,base64:btoa(raw)});}
