import {spawnSync} from 'node:child_process';
import {writeFileSync,mkdtempSync,rmSync} from 'node:fs';
import {tmpdir} from 'node:os';
import {join} from 'node:path';

export function github(repository,run=spawnSync) {
 if(!/^[A-Za-z0-9_][A-Za-z0-9_.-]*\/[A-Za-z0-9_][A-Za-z0-9_.-]*$/.test(repository??'') || repository.split('/').some(x=>x==='..'||x==='.')) throw Error('Invalid repository');
 return (path,{method,data,paginate=false,binary=false,optional=false,name,bytes}={})=>{
  let args=['api',`repos/${repository}${path?'/'+path:''}`],input=data?JSON.stringify(data):undefined;
  let r;
  const options={shell:false,timeout:120000,maxBuffer:1024*1024*1024};
  if(path.startsWith('upload/')) {
   // gh can determine Content-Length for a regular file, but not for stdin.
   const directory=mkdtempSync(join(tmpdir(),'services-release-upload-'));
   try {
    const file=join(directory,'asset');
    writeFileSync(file,bytes,{mode:0o600,flag:'wx'});
    args=['api',`https://uploads.github.com/repos/${repository}/releases/${path.split('/')[1]}/assets?name=${encodeURIComponent(name)}`,'--method','POST','-H','Content-Type: application/octet-stream','--input',file];
    r=run('gh',args,options);
   } finally {rmSync(directory,{recursive:true,force:true});}
  } else {
   if(paginate)args.push('--paginate','--slurp');if(binary)args.push('-H','Accept: application/octet-stream');if(method)args.push('--method',method,'--input','-');
   r=run('gh',args,{...options,input});
  }
  if(r.error||r.status!==0) {if(optional&&!r.error&&/\bHTTP 404\b/.test(String(r.stderr)))return null;throw Error(`GitHub request failed: ${r.error?.message||r.stderr||r.status}`);}
  return binary?Buffer.from(r.stdout):JSON.parse(String(r.stdout));
 };
}
