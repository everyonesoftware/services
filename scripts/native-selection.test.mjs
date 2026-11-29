import test from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync, writeFileSync, mkdirSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { execFileSync } from 'node:child_process';
import { affectedComponents, decideFromBaseline, selectComponents, serverBaseline } from './native-selection.mjs';
import { assertPublicationSources } from './native-release.mjs';

test('server baseline uses successful publication job even when notification failed, and includes manual publication',()=>{
 const source='a'.repeat(40);
 const api=(path)=>{
  if(path.startsWith('actions/workflows/'))return [{workflow_runs:[{id:1,event:'workflow_dispatch',head_branch:'main',head_sha:source,conclusion:'failure'},{id:2,event:'push',head_branch:'main',head_sha:'b'.repeat(40)}]}];
  if(path.startsWith('actions/runs/1/'))return [{jobs:[{name:'Server',conclusion:'success'},{name:'Notify Services of published image',conclusion:'failure'}]}];
  throw Error('Unexpected '+path);
 };
 assert.equal(serverBaseline(api),source);
});

test('explicit native targets are independent even before either platform has published',()=>{
 for(const target of ['android','windows']) {
  const decisions=[];
  const decide=({component,baseline})=>{decisions.push(component);return {build:baseline===null};};
  assert.deepEqual(selectComponents({baselines:{android:null,windows:null,server:null},target,decide}),{android:target==='android',windows:target==='windows',server:false});
  assert.deepEqual(decisions,[target],'must not inspect or build an unrequested platform');
 }
});
test('targeted selection never forces unchanged work and maintenance never evaluates builds',()=>{
 const decisions=[];
 const decide=({component,baseline})=>{decisions.push(component);return {build:baseline===null};};
 assert.deepEqual(selectComponents({baselines:{android:'a'.repeat(40),windows:'a'.repeat(40),server:'a'.repeat(40)},target:'windows',decide}),{android:false,windows:false,server:false});
 assert.deepEqual(decisions,['windows']);
 decisions.length=0;
 assert.deepEqual(selectComponents({baselines:{android:null,windows:null,server:null},target:'maintenance',decide}),{android:false,windows:false,server:false});
 assert.deepEqual(decisions,[]);
});

test('classifies native/server inputs independently and conservatively', () => {
  assert.deepEqual(affectedComponents(['apps/android/app/build.gradle.kts']), ['android']);
  assert.deepEqual(affectedComponents(['apps/windows/Services.App/App.xaml']), ['windows']);
  assert.deepEqual(affectedComponents(['internal/dashboard/server.go']), ['server']);
  assert.deepEqual(affectedComponents(['README.md', 'docs/NATIVE-RELEASES.md', 'scripts/current-downloads.mjs']), []);
  assert.deepEqual(affectedComponents(['unknown.lock']), ['android', 'windows', 'server']);
});
test('download-only exemptions do not swallow unknown inputs sharing their prefix',()=>{
 for(const path of ['scripts/current-downloads-runtime.mjs','scripts/current-downloads.mjs.lock','scripts/current-downloads/new-input']) {
  assert.deepEqual(affectedComponents([path]),['android','windows','server'],path);
 }
 assert.deepEqual(affectedComponents(['scripts/current-downloads.mjs','scripts/current-downloads.test.mjs']),[]);
});
test('release transport and selector changes do not select binaries',()=>{
 assert.deepEqual(affectedComponents(['scripts/release-transport.mjs','scripts/native-release.test.mjs','scripts/native-selection.mjs','scripts/native-selection.test.mjs']),[]);
 assert.deepEqual(affectedComponents(['scripts/release-transport-runtime.mjs']),['android','windows','server']);
});
test('real Git selection keeps first manual platform independent and shared workflow edits fail closed',()=>{
 const root=mkdtempSync(join(process.env.TMPDIR||tmpdir(),'services-shared-inputs-'));
 const git=(...args)=>execFileSync('git',['-C',root,...args],{encoding:'utf8'}).trim();
 const commit=(file,text)=>{mkdirSync(join(root,file,'..'),{recursive:true});writeFileSync(join(root,file),text);git('add','.');git('commit','-qm',file);return git('rev-parse','HEAD');};
 try {
  git('init','-q');git('config','user.email','test@example.invalid');git('config','user.name','Fixture');
  const base=commit('README.md','initial');
  for(const target of ['android','windows','server'])assert.deepEqual(selectComponents({root,baselines:{android:null,windows:null,server:null},target}),{android:target==='android',windows:target==='windows',server:target==='server'});
  for(const path of ['.github/workflows/verify-and-publish.yml','scripts/native-release.mjs','unknown-input.lock']) {
   const before=git('rev-parse','HEAD');
   commit(path,'shared source change');
   assert.deepEqual(selectComponents({root,baselines:{android:before,windows:before,server:before}}),{android:true,windows:true,server:true},path);
  }
  // A rename out of a platform must retain both the deletion and unknown input;
  // rename similarity must not hide either component's changed source.
  const android=commit('apps/android/input','payload');
  git('mv','apps/android/input','unknown-renamed-input');git('commit','-qm','rename to shared input');
  assert.deepEqual(selectComponents({root,baselines:{android,windows:android,server:android}}),{android:true,windows:true,server:true});
  assert.equal(decideFromBaseline({root,component:'android',baseline:base}).build,true);
 } finally {rmSync(root,{recursive:true,force:true});}
});
test('partial publication retry skips the successful source but still builds the missing platform',()=>{
 const root=mkdtempSync(join(process.env.TMPDIR||tmpdir(),'services-partial-'));
 const git=(...args)=>execFileSync('git',['-C',root,...args],{encoding:'utf8'}).trim();
 try {
  git('init','-q');git('config','user.email','test@example.invalid');git('config','user.name','Fixture');
  writeFileSync(join(root,'README.md'),'native release source');git('add','.');git('commit','-qm','source');
  const source=git('rev-parse','HEAD');
  // The independently verified Android publication advances Android only, even
  // when Windows failed and made the overall workflow conclusion a failure.
  const baselines={android:source,windows:null,server:source};
  assert.deepEqual(selectComponents({root,baselines}),{android:false,windows:true,server:false});
  writeFileSync(join(root,'README.md'),'download refresh only');git('add','.');git('commit','-qm','docs');
  assert.deepEqual(selectComponents({root,baselines}),{android:false,windows:true,server:false});
  assert.deepEqual(selectComponents({root,baselines:{...baselines,windows:source}}),{android:false,windows:false,server:false});
 } finally {rmSync(root,{recursive:true,force:true});}
});
test('real Git fixtures: only unpublished affected changes build; newer baseline suppresses stale rerun; divergence fails', () => {
  const root = mkdtempSync(join(process.env.TMPDIR || tmpdir(), 'services-selection-'));
  const git = (...args) => execFileSync('git', ['-C', root, ...args], {encoding:'utf8'}).trim();
  const commit = (file, text) => { mkdirSync(join(root, file, '..'), {recursive:true}); writeFileSync(join(root,file),text); git('add','.'); git('commit','-qm',file); return git('rev-parse','HEAD'); };
  try {
    git('init','-q'); git('config','user.email','test@example.invalid'); git('config','user.name','Fixture');
    const base = commit('README.md','initial');
    const android = commit('apps/android/input','new');
    assert.equal(decideFromBaseline({root, component:'android', baseline:base}).build,true);
    assert.equal(decideFromBaseline({root, component:'windows', baseline:base}).build,false);
    git('checkout','--detach',base);
    assert.throws(()=>assertPublicationSources({root,source:base,baselines:[android]}),/newer|diverge/);
    assert.throws(()=>assertPublicationSources({root,source:android,baselines:[]}),/checkout/);
    assertPublicationSources({root,source:base,baselines:[base]});
    assert.equal(decideFromBaseline({root, component:'android', baseline:android}).build,false);
    commit('apps/windows/input','diverged');
    assert.throws(() => decideFromBaseline({root,component:'android',baseline:android}), /diverge/);
    assert.equal(decideFromBaseline({root,component:'windows',baseline:null}).build,true);
  } finally { rmSync(root,{recursive:true,force:true}); }
});
