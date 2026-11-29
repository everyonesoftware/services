#!/usr/bin/env node
import {mkdirSync,writeFileSync} from 'node:fs';
import {join,resolve} from 'node:path';
import {pathToFileURL} from 'node:url';
import {github,verifiedPublications} from './native-release.mjs';
const start='<!-- current-downloads:start -->',end='<!-- current-downloads:end -->';
export function renderDownloads(inventory,repository) {
 const row=(platform,title)=>{
  const m=inventory[platform]?.manifest;
  if(!m)return `| ${title} | — | Not yet published | Awaiting verified publication. |`;
  const file=platform==='android'?m.file:m.installer.file;
  const url=`https://github.com/${repository}/releases/download/${m.tag}/${file}`;
  const status=platform==='android'?'Signed APK; install manually on your device.':'Unsigned installer; Windows may display a security warning.';
  return `| ${title} | ${m.version} | [${platform==='android'?'Download APK':'Download installer (.exe)'}](${url}) · [SHA-256](${url}.sha256) | ${status} |`;
 };
 return ['## Current downloads','','Each platform links to its latest verified publication. Unchanged platforms retain their existing version.','','| Platform | Version | Download | Status |','| --- | --- | --- | --- |',row('windows','Windows x64'),row('android','Android'),'| Web / server | Included in server | [GHCR container](https://github.com/'+repository+'/pkgs/container/services) | Host your own Services server; the working web dashboard is included, not a separate download. |','','Native apps require your own Services server; no hosted service is provided.'].join('\n');
}
export function replaceDownloads(text,table) {
 if(text.split(start).length!==2||text.split(end).length!==2||text.indexOf(end)<text.indexOf(start))throw Error('Malformed or missing current-downloads markers');
 return text.slice(0,text.indexOf(start))+`${start}\n${table}\n${end}`+text.slice(text.indexOf(end)+end.length);
}
export function refreshDownloads({api,repository,publish=false,inventory}) {
 inventory??=verifiedPublications(api);
 const table=renderDownloads(inventory,repository);
 const branch=api('').default_branch;if(typeof branch!=='string'||!branch)throw Error('Missing default branch');
 const path=`contents/README.md?ref=${encodeURIComponent(branch)}`,original=api(path);
 if(original.encoding!=='base64'||typeof original.content!=='string'||!original.sha)throw Error('Invalid README response');
 const remote=Buffer.from(original.content,'base64').toString('utf8'),readme=replaceDownloads(remote,table);
 const releases=api('releases?per_page=100',{paginate:true}).flat().filter(r=>!r.draft&&!r.prerelease&&/^v0\.1\.[1-9][0-9]*$/.test(r.tag_name)).sort((a,b)=>Number(b.tag_name.split('.').at(-1))-Number(a.tag_name.split('.').at(-1)));
 const target=releases[0];
 const releaseNotes=target?.body?replaceDownloads(target.body,table):`${start}\n${table}\n${end}`;
 if(publish) {
  // Release PATCH has no documented CAS. All automated writers MUST share the workflow's publication lock.
  if(target) {
   const fresh=api(`releases/${target.id}`);
   if(fresh.body!==target.body||fresh.tag_name!==target.tag_name||fresh.draft||fresh.prerelease)throw Error('Release changed during refresh');
   if(releaseNotes!==(target.body??''))api(`releases/${target.id}`,{method:'PATCH',data:{body:releaseNotes}});
   const confirmed=api(`releases/${target.id}`);if(confirmed.body!==releaseNotes||confirmed.tag_name!==target.tag_name||confirmed.draft||confirmed.prerelease)throw Error('Release readback mismatch');
  }
  if(readme!==remote)api('contents/README.md',{method:'PUT',data:{branch,sha:original.sha,message:'docs: refresh current Services downloads',content:Buffer.from(readme).toString('base64')}});
  const confirmed=api(path);if(confirmed.encoding!=='base64'||Buffer.from(confirmed.content,'base64').toString('utf8')!==readme)throw Error('README readback mismatch');
 }
 return {inventory,table,readme,releaseNotes,published:publish};
}
export function main(args=process.argv.slice(2)) {
 const publish=args.includes('--publish'),index=args.indexOf('--output-directory'),directory=index<0?null:args[index+1];
 if(!publish&&!directory)throw Error('Preview requires --output-directory PATH');
 const repository=process.env.GITHUB_REPOSITORY,result=refreshDownloads({repository,api:github(repository),publish});
 if(directory){mkdirSync(directory,{recursive:true});writeFileSync(join(directory,'README.md'),result.readme);writeFileSync(join(directory,'release-notes.md'),result.releaseNotes+'\n');}
 console.log(JSON.stringify({published:result.published,android:result.inventory.android?.manifest.version??null,windows:result.inventory.windows?.manifest.version??null}));
}
if(process.argv[1]&&import.meta.url===pathToFileURL(resolve(process.argv[1])).href){try{main();}catch(e){console.error(e.message);process.exitCode=1;}}
