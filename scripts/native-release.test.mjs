import test from 'node:test';
import assert from 'node:assert/strict';
import {createHash} from 'node:crypto';
import {existsSync,readFileSync} from 'node:fs';
import {validateInventory, publishRelease, verifiedPublications, github} from './native-release.mjs';
const sha='a'.repeat(40), digest=b=>createHash('sha256').update(b).digest('hex');
function fixture() {
 const file='services-android-0.1.2.apk', bytes=Buffer.from('real APK fixture boundary bytes');
 const manifest={schemaVersion:1,platform:'android',version:'0.1.2',versionCode:2,sourceCommit:sha,packageId:'com.everyonesoftware.services',file,sha256:digest(bytes),certificateSha256:'b'.repeat(64),tag:'v0.1.2'};
 return {manifest,files:new Map([[file,bytes],[file+'.sha256',Buffer.from(`${digest(bytes)}  ${file}\n`)],['services-android-release.json',Buffer.from(JSON.stringify(manifest))]])};
}
function boundary(f=fixture()) {
 let release=null; const assets=new Map(), calls=[];
 const api=(path,o={})=>{
 calls.push([path,o]);
 if(path==='releases?per_page=100') return [release?[release]:[]];
 if(path==='git/ref/tags/v0.1.2') return {object:{type:'commit',sha}};
 if(path==='releases'&&o.method==='POST') return release={id:1,tag_name:'v0.1.2',target_commitish:sha,draft:true,prerelease:false,body:''};
 if(path==='releases/1/assets?per_page=100') return [[...assets.values()].map((a,i)=>({id:i+1,name:a.name,size:a.bytes.length,state:'uploaded'}))];
 if(path.startsWith('releases/assets/')) return [...assets.values()][Number(path.split('/').at(-1))-1].bytes;
 if(path==='releases/1'&&o.method==='PATCH') return Object.assign(release,o.data);
 if(path==='releases/1') return {...release};
 if(path==='upload/1') {assets.set(o.name,{name:o.name,bytes:Buffer.from(o.bytes)}); return {};}
 throw Error('Unexpected '+path);
 };
 return {api,assets,calls,get release(){return release;}};
}
test('validates bytes and exact package/version identity, not just filenames',()=>{
 const f=fixture(); assert.equal(validateInventory(f.files,'android').sourceCommit,sha);
 f.files.set(f.manifest.file,Buffer.from('corrupt'));
 assert.throws(()=>validateInventory(f.files,'android'),/hash/);
 const g=fixture();g.manifest.versionCode=3;g.files.set('services-android-release.json',Buffer.from(JSON.stringify(g.manifest)));
 assert.throws(()=>validateInventory(g.files,'android'),/identity/);
});
test('publication exact-source no-clobber, byte readback, then finalizes; rerun is idempotent',()=>{
 const f=fixture(),b=boundary(f);
 publishRelease({api:b.api,inventories:[f.files],source:sha,version:'0.1.2'});
 assert.equal(b.release.draft,false);
 assert.equal(verifiedPublications(b.api).android.manifest.version,'0.1.2');
 const uploads=b.calls.filter(([p])=>p==='upload/1').length;
 publishRelease({api:b.api,inventories:[f.files],source:sha,version:'0.1.2'});
 assert.equal(b.calls.filter(([p])=>p==='upload/1').length,uploads);
 b.assets.get(f.manifest.file).bytes=Buffer.from('tampered');
 assert.throws(()=>publishRelease({api:b.api,inventories:[f.files],source:sha,version:'0.1.2'}),/clobber/);
});
test('fails closed for wrong tag, wrong source, and readback corruption',()=>{
 const f=fixture(), b=boundary();
 assert.throws(()=>publishRelease({api:b.api,inventories:[f.files],source:'c'.repeat(40),version:'0.1.2'}),/source/);
 const wrong=(path,o)=>path.startsWith('git/ref/')?{object:{type:'commit',sha:'c'.repeat(40)}}:b.api(path,o);
 assert.throws(()=>publishRelease({api:wrong,inventories:[f.files],source:sha,version:'0.1.2'}),/tag/);
 const bad=(path,o)=>path.startsWith('releases/assets/')?Buffer.from('corrupt'):b.api(path,o);
 assert.throws(()=>publishRelease({api:bad,inventories:[f.files],source:sha,version:'0.1.2'}),/readback/);
 assert.equal(b.release.draft,true);
});
test('tag changes during upload prevent final stable publication',()=>{
 const b=boundary(),f=fixture();
 const api=(path,o)=>path==='git/ref/tags/v0.1.2'&&b.assets.size?{object:{type:'commit',sha:'c'.repeat(40)}}:b.api(path,o);
 assert.throws(()=>publishRelease({api,inventories:[f.files],source:sha,version:'0.1.2'}),/tag.*changed/);
 assert.equal(b.release.draft,true);
});
test('first publication creates and reads back an exact-source tag before draft release',()=>{
 const b=boundary(), f=fixture();let tag=null,created=false;
 const api=(path,o={})=>{
  if(path==='git/ref/tags/v0.1.2')return tag?{object:{type:'commit',sha:tag}}:null;
  if(path==='git/refs'&&o.method==='POST'){assert.deepEqual(o.data,{ref:'refs/tags/v0.1.2',sha});tag=o.data.sha;created=true;return {};}
  if(path==='releases'&&o.method==='POST')assert.equal(created,true);
  return b.api(path,o);
 };
 publishRelease({api,inventories:[f.files],source:sha,version:'0.1.2'});
 assert.equal(tag,sha);assert.equal(b.release.draft,false);
});
test('Windows inventory validates actual feed membership and package bytes',()=>{
 const setup='ServicesWindows-win-x64-Setup.exe', pkg='ServicesWindows-0.1.2-win-x64-full.nupkg';
 const packageBytes=Buffer.from('fixture nupkg');
 const entry={FileName:pkg,Version:'0.1.2',PackageId:'ServicesWindows',Type:'Full',Size:packageBytes.length,SHA256:digest(packageBytes)};
 const files=new Map([[setup,Buffer.from('fixture executable')],[pkg,packageBytes],['releases.win-x64.json',Buffer.from(JSON.stringify({Assets:[entry]}))]]);
 const manifest={schemaVersion:1,platform:'windows',version:'0.1.2',sourceCommit:sha,packageId:'ServicesWindows',tag:'v0.1.2',installer:{file:setup,sha256:digest(files.get(setup))},package:{file:pkg,sha256:digest(files.get(pkg))},feed:{file:'releases.win-x64.json',sha256:digest(files.get('releases.win-x64.json'))}};
 files.set(setup+'.sha256',Buffer.from(`${manifest.installer.sha256}  ${setup}\r\n`));
 files.set('services-windows-release.json',Buffer.from(JSON.stringify(manifest)));
 assert.equal(validateInventory(files,'windows').version,'0.1.2');
 entry.SHA256='f'.repeat(64);
 files.set('releases.win-x64.json',Buffer.from(JSON.stringify({Assets:[entry]})));
 manifest.feed.sha256=digest(files.get('releases.win-x64.json'));
 files.set('services-windows-release.json',Buffer.from(JSON.stringify(manifest)));
 assert.throws(()=>validateInventory(files,'windows'),/Feed.*hash/);
 entry.SHA256=digest(packageBytes);
 files.set('releases.win-x64.json',Buffer.from(JSON.stringify({Assets:[entry]})));
 manifest.feed.sha256=digest(files.get('releases.win-x64.json'));
 files.set('services-windows-release.json',Buffer.from(JSON.stringify(manifest)));
 files.set(pkg,Buffer.from('wrong bytes'));assert.throws(()=>validateInventory(files,'windows'),/hash/);
});
test('gh boundary uses no shell and only 404 is optional',()=>{
 const calls=[]; const api=github('everyonesoftware/services',(cmd,args,opts)=>{calls.push({cmd,args,opts});return {status:0,stdout:Buffer.from('[]')};});
 assert.deepEqual(api('releases?per_page=100',{paginate:true}),[]);
 assert.equal(calls[0].opts.shell,false);
 assert.ok(calls[0].args.includes('--slurp'));
 assert.throws(()=>github('../bad'));
});
test('gh supplies binary assets from a length-known file and cleans up on failure',()=>{
 const bytes=Buffer.from([0,0xff,0xc3,0xa9,0x0a]);
 let file;
 const api=github('everyonesoftware/services',(cmd,args,opts)=>{
  assert.equal(cmd,'gh');
  file=args[args.indexOf('--input')+1];
  assert.notEqual(file,'-');
  assert.deepEqual(readFileSync(file),bytes);
  assert.equal(opts.input,undefined);
  return {status:1,stderr:'upload rejected'};
 });
 assert.throws(()=>api('upload/1',{name:'installer.exe',bytes}),/upload rejected/);
 assert.equal(existsSync(file),false);
});
