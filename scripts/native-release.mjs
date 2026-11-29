#!/usr/bin/env node
import {spawnSync,execFileSync} from 'node:child_process';
import {createHash} from 'node:crypto';
import {readFileSync,writeFileSync,mkdirSync,readdirSync,mkdtempSync,rmSync} from 'node:fs';
import {tmpdir} from 'node:os';
import {join,resolve} from 'node:path';

import {pathToFileURL} from 'node:url';
export const hash=bytes=>createHash('sha256').update(bytes).digest('hex');
const shaPattern=/^[a-f0-9]{40}$/, hashPattern=/^[a-f0-9]{64}$/;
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
export function identity(root='.') {
 const git=(...args)=>execFileSync('git',['-C',root,...args],{encoding:'utf8'}).trim();
 if(git('rev-parse','--is-shallow-repository')!=='false')throw Error('Full Git history required');
 const count=Number(git('rev-list','--count','HEAD')), source=git('rev-parse','HEAD');
 if(!Number.isInteger(count)||count<1||count>65534||!shaPattern.test(source))throw Error('Invalid release identity');
 return {count,version:`0.1.${count}`,source,tag:`v0.1.${count}`};
}
export function assertPublicationSources({root='.',source,baselines}) {
 if(identity(root).source!==source)throw Error('Publication source differs from exact checkout');
 for(const baseline of baselines.filter(Boolean)) {
  if(!shaPattern.test(baseline))throw Error('Invalid publication baseline');
  const result=spawnSync('git',['-C',root,'merge-base','--is-ancestor',baseline,source],{shell:false});
  if(result.status!==0)throw Error('Published source is newer or diverges; refusing stale publication');
 }
}
export function validateInventory(files,platform) {
 const manifestName=`services-${platform}-release.json`;
 if(!files.has(manifestName)||files.get(manifestName).length>65536)throw Error('Missing or oversized manifest');
 const m=JSON.parse(files.get(manifestName));
 const n=Number(/^0\.1\.([1-9][0-9]*)$/.exec(m.version)?.[1]);
 if(m.schemaVersion!==1||m.platform!==platform||!shaPattern.test(m.sourceCommit)||!Number.isInteger(n)||n>65534||m.tag!==`v${m.version}`)throw Error('Invalid manifest identity');
 const check=(name,digest)=>{
  if(typeof name!=='string'||!/^[A-Za-z0-9][A-Za-z0-9._-]*$/.test(name)||!hashPattern.test(digest)||!files.has(name)||files.get(name).length===0||hash(files.get(name))!==digest)throw Error('Asset hash mismatch');
 };
 const checksum=(name,digest)=>{const bytes=files.get(name+'.sha256')?.toString();if(bytes!==`${digest}  ${name}\n`&&bytes!==`${digest}  ${name}\r\n`)throw Error('Invalid checksum sidecar');};
 if(platform==='android') {
  if(m.packageId!=='com.everyonesoftware.services'||m.versionCode!==n||m.file!==`services-android-${m.version}.apk`||!hashPattern.test(m.certificateSha256))throw Error('Invalid Android identity');
  check(m.file,m.sha256);checksum(m.file,m.sha256);
 } else if(platform==='windows') {
  if(m.packageId!=='ServicesWindows'||m.installer?.file!=='ServicesWindows-win-x64-Setup.exe'||m.package?.file!==`ServicesWindows-${m.version}-win-x64-full.nupkg`||m.feed?.file!=='releases.win-x64.json')throw Error('Invalid Windows identity');
  for(const key of ['installer','package','feed'])check(m[key].file,m[key].sha256);
  checksum(m.installer.file,m.installer.sha256);
  const feed=JSON.parse(files.get(m.feed.file));
  const entries=feed.Assets??feed.assets;
  if(!Array.isArray(entries)||entries.length!==1)throw Error('Feed must contain exactly one full package');
  const entry=entries[0], packageBytes=files.get(m.package.file);
  if((entry.FileName??entry.fileName)!==m.package.file||String(entry.Version??entry.version)!==m.version||(entry.PackageId??entry.packageId)!=='ServicesWindows'||(entry.Type??entry.type)!=='Full'||(entry.Size??entry.size)!==packageBytes.length)throw Error('Feed/package identity mismatch');
  const sha256=entry.SHA256??entry.sha256,sha1=entry.SHA1??entry.sha1;
  if(!sha256&&!sha1)throw Error('Feed package hash missing');
  if(sha256&&(!/^[a-fA-F0-9]{64}$/.test(sha256)||sha256.toLowerCase()!==hash(packageBytes)))throw Error('Feed package hash mismatch');
  if(sha1&&(!/^[a-fA-F0-9]{40}$/.test(sha1)||sha1.toLowerCase()!==createHash('sha1').update(packageBytes).digest('hex')))throw Error('Feed package hash mismatch');
  if(files.has('RELEASES-win-x64')&&files.get('RELEASES-win-x64').length===0)throw Error('Empty legacy feed');
 } else throw Error('Invalid platform');
 for(const name of files.keys())if(!/^[A-Za-z0-9][A-Za-z0-9._-]*$/.test(name))throw Error('Unsafe asset name');
 return m;
}
export function readInventory(directory) {return new Map(readdirSync(directory,{withFileTypes:true}).filter(e=>e.isFile()).map(e=>[e.name,readFileSync(join(directory,e.name))]));}
function tagSource(api,tag) {
 let object=api(`git/ref/tags/${tag}`,{optional:true})?.object;const seen=new Set();
 while(object?.type==='tag') {if(!shaPattern.test(object.sha)||seen.has(object.sha)||seen.size>=16)throw Error('Invalid tag chain');seen.add(object.sha);object=api(`git/tags/${object.sha}`).object;}
 if(object&&object.type!=='commit')throw Error('Invalid tag target');return object?.sha??null;
}
export function verifiedPublications(api) {
 const result={android:null,windows:null};
 const releases=api('releases?per_page=100',{paginate:true}).flat().filter(r=>!r.draft&&!r.prerelease&&/^v0\.1\.[1-9][0-9]*$/.test(r.tag_name)).sort((a,b)=>Number(b.tag_name.split('.').at(-1))-Number(a.tag_name.split('.').at(-1)));
 for(const release of releases) {
  const assets=api(`releases/${release.id}/assets?per_page=100`,{paginate:true}).flat();
  for(const platform of ['android','windows']) {
   if(result[platform]||!assets.some(a=>a.name===`services-${platform}-release.json`))continue;
   const files=new Map();
   // Every visible byte is verified; incomplete/duplicate assets are never a baseline.
   for(const a of assets) {
    if(a.state!=='uploaded'||!Number.isSafeInteger(a.size)||a.size<1||files.has(a.name))throw Error('Invalid published asset inventory');
    const bytes=api(`releases/assets/${a.id}`,{binary:true});if(bytes.length!==a.size)throw Error('Published asset byte mismatch');files.set(a.name,bytes);
   }
   const manifest=validateInventory(files,platform);
   if(manifest.tag!==release.tag_name||manifest.sourceCommit!==release.target_commitish||tagSource(api,release.tag_name)!==manifest.sourceCommit)throw Error('Published source/tag mismatch');
   result[platform]={manifest,release,files};
  }
  if(result.android&&result.windows)break;
 }
 return result;
}
export function publishRelease({api,inventories,source,version}) {
 if(!shaPattern.test(source)||!/^0\.1\.[1-9][0-9]*$/.test(version))throw Error('Invalid source/version');
 const files=new Map();
 for(const inventory of inventories) {
  const platforms=['android','windows'].filter(p=>inventory.has(`services-${p}-release.json`));
  if(platforms.length!==1)throw Error('Expected one platform inventory');
  const m=validateInventory(inventory,platforms[0]);if(m.sourceCommit!==source||m.version!==version)throw Error('Inventory source/version mismatch');
  for(const [name,bytes] of inventory){if(files.has(name)&&!files.get(name).equals(bytes))throw Error('Conflicting inventory');files.set(name,bytes);}
 }
 if(!files.size)return null;
 const tag=`v${version}`,target=tagSource(api,tag);if(target&&target!==source)throw Error('Existing tag source mismatch');
 if(!target) {
  api('git/refs',{method:'POST',data:{ref:`refs/tags/${tag}`,sha:source}});
  if(tagSource(api,tag)!==source)throw Error('Created tag source readback mismatch');
 }
 let release=api('releases?per_page=100',{paginate:true}).flat().find(r=>r.tag_name===tag);
 if(release&&(release.target_commitish!==source||release.prerelease))throw Error('Existing release source mismatch');
 if(!release)release=api('releases',{method:'POST',data:{tag_name:tag,target_commitish:source,name:`Services ${version}`,body:'',draft:true,prerelease:false,generate_release_notes:false,make_latest:'false'}});
 if(tagSource(api,tag)!==source)throw Error('Release tag source mismatch');
 const existing=api(`releases/${release.id}/assets?per_page=100`,{paginate:true}).flat();
 for(const [name,bytes] of files) {
  const matches=existing.filter(a=>a.name===name);
  if(matches.length>1)throw Error('Duplicate asset');
  if(matches.length && (matches[0].state!=='uploaded'||!api(`releases/assets/${matches[0].id}`,{binary:true}).equals(bytes)))throw Error('Refusing to clobber existing asset');
 }
 for(const [name,bytes] of files)if(!existing.some(a=>a.name===name))api(`upload/${release.id}`,{name,bytes});
 const uploaded=api(`releases/${release.id}/assets?per_page=100`,{paginate:true}).flat();
 for(const [name,bytes] of files) {
  const matches=uploaded.filter(a=>a.name===name&&a.state==='uploaded');
  if(matches.length!==1||matches[0].size!==bytes.length||!api(`releases/assets/${matches[0].id}`,{binary:true}).equals(bytes))throw Error('Asset readback mismatch');
 }
 if(tagSource(api,tag)!==source)throw Error('Release tag source changed during publication');
 const fresh=api(`releases/${release.id}`);
 if(fresh.tag_name!==tag||fresh.target_commitish!==source||fresh.prerelease)throw Error('Release source changed during publication');
 api(`releases/${release.id}`,{method:'PATCH',data:{draft:false,prerelease:false,make_latest:'legacy'}});
 const confirmed=api(`releases/${release.id}`);if(confirmed.draft||confirmed.tag_name!==tag||confirmed.target_commitish!==source||tagSource(api,tag)!==source)throw Error('Release readback mismatch');
 return confirmed;
}
export function packageAndroid({apk,directory,certificateSha256,...id}) {
 const file=`services-android-${id.version}.apk`,bytes=readFileSync(apk);
 const manifest={schemaVersion:1,platform:'android',version:id.version,versionCode:id.count,sourceCommit:id.source,packageId:'com.everyonesoftware.services',file,sha256:hash(bytes),certificateSha256,tag:id.tag};
 const files=new Map([[file,bytes],[file+'.sha256',Buffer.from(`${manifest.sha256}  ${file}\n`)],['services-android-release.json',Buffer.from(JSON.stringify(manifest,null,2)+'\n')]]);
 validateInventory(files,'android');mkdirSync(directory,{recursive:true});for(const [name,data]of files)writeFileSync(join(directory,name),data);return manifest;
}
export function main(args=process.argv.slice(2)) {
 const [command,...rest]=args, options={};for(let i=0;i<rest.length;i+=2){if(!rest[i]?.startsWith('--')||!rest[i+1]||options[rest[i]])throw Error('Invalid arguments');options[rest[i]]=rest[i+1];}
 if(command==='version')console.log(JSON.stringify(identity()));
 else if(command==='android-package') {
  const apk=options['--apk'],tool=join(process.env.ANDROID_HOME,'build-tools','36.0.0','apksigner'+(process.platform==='win32'?'.bat':''));
  const output=execFileSync(tool,['verify','--verbose','--print-certs',apk],{encoding:'utf8'});
  const certificateSha256=/Signer #1 certificate SHA-256 digest: ([a-f0-9]{64})/i.exec(output)?.[1].toLowerCase();
  if(!certificateSha256)throw Error('Cannot verify signing certificate');
  const analyzer=join(process.env.ANDROID_HOME,'cmdline-tools','latest','bin','apkanalyzer');
  const query=(key)=>execFileSync(analyzer,['manifest',key,apk],{encoding:'utf8'}).trim();const id=identity();
  if(query('application-id')!=='com.everyonesoftware.services'||query('version-name')!==id.version||query('version-code')!==String(id.count))throw Error('APK package identity mismatch');
  packageAndroid({apk,directory:options['--directory'],certificateSha256,...id});
 } else if(command==='validate') {const files=readInventory(options['--directory']);console.log(JSON.stringify(validateInventory(files,options['--platform'])));}
 else if(command==='publish') {
  const inventories=['android','windows'].map(p=>options[`--${p}`]).filter(Boolean).map(readInventory);
  if(inventories.length) {
   const api=github(process.env.GITHUB_REPOSITORY), id=identity(),published=verifiedPublications(api);
   const baselines=inventories.map(files=>{
    const platform=['android','windows'].find(p=>files.has(`services-${p}-release.json`));
    if(!platform)throw Error('Missing platform manifest');
    validateInventory(files,platform);return published[platform]?.manifest.sourceCommit??null;
   });
   assertPublicationSources({source:id.source,baselines});
   publishRelease({api,inventories,...id});
  }
 } else throw Error('Unknown native-release command');
}
if(process.argv[1]&&import.meta.url===pathToFileURL(resolve(process.argv[1])).href){try{main();}catch(e){console.error(e.message);process.exitCode=1;}}
