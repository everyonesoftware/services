import test from 'node:test';
import assert from 'node:assert/strict';
import {renderDownloads,replaceDownloads,refreshDownloads} from './current-downloads.mjs';
const markers='before\n<!-- current-downloads:start -->\nold\n<!-- current-downloads:end -->\nafter';
test('tables independently retain platform versions and never invent unreleased downloads',()=>{
 const inventory={android:{manifest:{version:'0.1.2',tag:'v0.1.2',file:'services-android-0.1.2.apk'}},windows:null};
 const text=renderDownloads(inventory,'everyonesoftware/services');
 assert.match(text,/0\.1\.2/);assert.match(text,/v0\.1\.2\/services-android-0\.1\.2.apk/);
 assert.match(text,/Windows x64.*Not yet published/);assert.match(text,/GHCR/);
 assert.equal(replaceDownloads(markers,'new'),'before\n<!-- current-downloads:start -->\nnew\n<!-- current-downloads:end -->\nafter');
 assert.throws(()=>replaceDownloads('# Services','table'),/markers/);
 assert.throws(()=>replaceDownloads(markers+'<!-- current-downloads:end -->','table'),/markers/);
});
test('Music-style status column keeps checksum beside downloads and states the required own server honestly',()=>{
 const inventory={android:{manifest:{version:'0.1.2',tag:'v0.1.2',file:'services-android-0.1.2.apk'}},windows:{manifest:{version:'0.1.1',tag:'v0.1.1',installer:{file:'ServicesWindows-win-x64-Setup.exe'}}}};
 const text=renderDownloads(inventory,'everyonesoftware/services');
 assert.match(text,/\| Platform \| Version \| Download \| Status \|/);
 const rows=text.split('\n').filter(line=>line.startsWith('| '));
 assert.ok(rows.every(row=>row.split('|').length===6));
 assert.match(rows.find(row=>row.startsWith('| Android ')),/0\.1\.2.*Download APK.* · \[SHA-256\].*\| Signed APK/);
 assert.match(rows.find(row=>row.startsWith('| Windows ')),/0\.1\.1.*Download installer.* · \[SHA-256\].*\| Unsigned installer/);
 assert.match(rows.find(row=>row.startsWith('| Web / server ')),/Included in server.*GHCR container.*Host your own Services server/);
 assert.match(text,/Native apps require your own Services server/);
 assert.doesNotMatch(renderDownloads({},'everyonesoftware/services'),/Signed APK|\[Download APK\]|\[Download installer/);
});
test('README publication passes original blob SHA CAS and verifies exact remote bytes',()=>{
 let content=markers,body='',put;
 const api=(path,o={})=>{
  if(path==='')return {default_branch:'main'};
  if(path.startsWith('contents/README.md?'))return {encoding:'base64',sha:'blob-before',content:Buffer.from(content).toString('base64')};
  if(path==='contents/README.md'){put=o.data;assert.equal(put.sha,'blob-before');content=Buffer.from(put.content,'base64').toString();return {};}
  if(path==='releases?per_page=100')return [[{id:1,tag_name:'v0.1.2',draft:false,prerelease:false,body}]];
  if(path==='releases/1'&&o.method==='PATCH'){body=o.data.body;return {};}
  if(path==='releases/1')return {id:1,tag_name:'v0.1.2',draft:false,prerelease:false,body};
  throw Error(path);
 };
 const result=refreshDownloads({api,repository:'everyonesoftware/services',publish:true,inventory:{android:null,windows:null}});
 assert.ok(put);assert.equal(result.readme,content);assert.equal(result.releaseNotes,body);
});
test('release refresh replaces only its unique managed block and previews the full preserved body',()=>{
 let body='Release highlights\r\n\r\n'+markers+'\nOperator upgrade notes: back up your server first.\n';
 const before=body,writes=[];
 const api=(path,o={})=>{
  if(path==='')return {default_branch:'main'};
  if(path.startsWith('contents/README.md?'))return {encoding:'base64',sha:'blob',content:Buffer.from(replaceDownloads(markers,renderDownloads({},'everyonesoftware/services'))).toString('base64')};
  if(path==='releases?per_page=100')return [[{id:1,tag_name:'v0.1.2',draft:false,prerelease:false,body}]];
  if(path==='releases/1'&&o.method==='PATCH'){writes.push(o.data);body=o.data.body;return {};}
  if(path==='releases/1')return {id:1,tag_name:'v0.1.2',draft:false,prerelease:false,body};
  throw Error('Unexpected '+path);
 };
 const options={api,repository:'everyonesoftware/services',inventory:{android:null,windows:null}};
 const preview=refreshDownloads(options);
 assert.equal(body,before);assert.deepEqual(writes,[]);
 const result=refreshDownloads({...options,publish:true});
 assert.equal(body,replaceDownloads(before,result.table));
 assert.equal(preview.releaseNotes,replaceDownloads(before,preview.table));
 assert.equal(result.releaseNotes,body);assert.equal(writes.length,1);
 refreshDownloads({...options,publish:true});assert.equal(writes.length,1,'identical refresh is read-only');
});
test('empty release bodies alone bootstrap managed markers; nonempty unmarked or malformed bodies fail before writes',()=>{
 const invalid=['Release highlights without markers',' ', '<!-- current-downloads:start -->only start', '<!-- current-downloads:end -->only end', '<!-- current-downloads:end --><!-- current-downloads:start -->',markers+'<!-- current-downloads:start -->',markers+'<!-- current-downloads:end -->'];
 for(const initial of ['',null,...invalid]) {
  let body=initial,content=markers;const writes=[];
  const api=(path,o={})=>{
   if(o.method)writes.push([path,o]);
   if(path==='')return {default_branch:'main'};
   if(path.startsWith('contents/README.md?'))return {encoding:'base64',sha:'blob',content:Buffer.from(content).toString('base64')};
   if(path==='contents/README.md'){content=Buffer.from(o.data.content,'base64').toString();return {};}
   if(path==='releases?per_page=100')return [[{id:1,tag_name:'v0.1.2',draft:false,prerelease:false,body}]];
   if(path==='releases/1'&&o.method==='PATCH'){body=o.data.body;return {};}
   if(path==='releases/1')return {id:1,tag_name:'v0.1.2',draft:false,prerelease:false,body};
   throw Error('Unexpected '+path);
  };
  const run=()=>refreshDownloads({api,repository:'everyonesoftware/services',publish:true,inventory:{}});
  if(initial===''||initial===null) {
   const result=run();assert.equal(body,`<!-- current-downloads:start -->\n${result.table}\n<!-- current-downloads:end -->`);
  } else {assert.throws(run,/markers/,JSON.stringify(initial));assert.deepEqual(writes,[]);}
 }
});
test('README CAS conflicts propagate without retrying against a newer blob',()=>{
 let writes=0;
 const api=(path,o={})=>{
  if(path==='')return {default_branch:'main'};
  if(path.startsWith('contents/README.md?'))return {encoding:'base64',sha:'old-blob',content:Buffer.from(markers).toString('base64')};
  if(path==='releases?per_page=100')return [[]];
  if(path==='contents/README.md'){writes++;assert.equal(o.data.sha,'old-blob');throw Error('HTTP 409 conflict');}
  throw Error(path);
 };
 assert.throws(()=>refreshDownloads({api,repository:'everyonesoftware/services',publish:true,inventory:{android:null,windows:null}}),/409/);
 assert.equal(writes,1);
});
test('README CAS conflict and release concurrent edits fail closed',()=>{
 let read=0;
 const api=(path,o={})=>{
  if(path==='')return {default_branch:'main'};
  if(path.startsWith('contents/'))return {encoding:'base64',sha:'blob',content:Buffer.from(markers).toString('base64')};
  if(path==='releases?per_page=100')return [[{id:1,tag_name:'v0.1.1',draft:false,prerelease:false,body:markers}]];
  if(path==='releases/1')return {id:1,tag_name:'v0.1.1',draft:false,prerelease:false,body:++read?'human edit':'original'};
  throw Error('Unexpected write '+path);
 };
 assert.throws(()=>refreshDownloads({api,repository:'everyonesoftware/services',publish:true,inventory:{android:null,windows:null}}),/changed/);
});
