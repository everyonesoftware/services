#!/usr/bin/env node
import { execFileSync, spawnSync } from 'node:child_process';
import { appendFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { pathToFileURL } from 'node:url';
import { github, verifiedPublications } from './native-release.mjs';
export const components = ['android', 'windows', 'server'];
const releaseScript = 'scripts/native-release.mjs';
// The last pre-split publications used the same packaging code with an inline
// GitHub adapter. Exempt only this exact before/after pair, never arbitrary
// edits to the shared packaging and validation script.
const inlineReleaseEntry = `100644 blob ea505d346f9e6142968a51562f30c33b6b9c5542\t${releaseScript}`;
const splitReleaseEntry = `100644 blob 3c1532ede366c3841395cb8c722d1677dcc4ad37\t${releaseScript}`;
export function affectedComponents(paths) {
  const selected = new Set();
  for (const path of paths) {
    if (/^(?:docs\/|README\.md$|AGENTS\.md$|scripts\/(?:current-downloads(?:\.test)?|release-transport|native-selection(?:\.test)?|native-release\.test)\.mjs$)/.test(path)) continue;
    if (path.startsWith('apps/android/')) selected.add('android');
    else if (path.startsWith('apps/windows/')) selected.add('windows');
    else if (/^(?:internal\/|cmd\/|web\/|Dockerfile$|\.dockerignore$|go\.(?:mod|sum)$|scripts\/(?:publish|publisher)-)/.test(path)) selected.add('server');
    else components.forEach(c => selected.add(c));
  }
  return components.filter(c => selected.has(c));
}
export function decideFromBaseline({root = '.', component, baseline}) {
  if (!components.includes(component)) throw new Error('Invalid component');
  const git = (...args) => execFileSync('git',['-C',root,...args],{encoding:'utf8'}).trim();
  if (git('rev-parse','--is-shallow-repository') !== 'false') throw new Error('Full history required');
  const head = git('rev-parse','HEAD');
  if (!/^[a-f0-9]{40}$/.test(head) || (baseline !== null && !/^[a-f0-9]{40}$/.test(baseline))) throw new Error('Invalid source');
  if (baseline === null) return {build:true,head,baseline};
  const ancestor = (a,b) => { const r=spawnSync('git',['-C',root,'merge-base','--is-ancestor',a,b]); if (![0,1].includes(r.status)) throw new Error('Cannot establish ancestry'); return r.status===0; };
  if (!ancestor(baseline,head)) {
    if (ancestor(head,baseline)) return {build:false,head,baseline};
    throw new Error('Published source diverges from HEAD');
  }
  const paths = execFileSync('git',['-C',root,'diff','--name-only','-z','--no-renames',baseline,head,'--'],{encoding:'utf8'}).split('\0').filter(Boolean);
  const transportSplit = paths.includes(releaseScript) &&
    git('ls-tree',baseline,'--',releaseScript)===inlineReleaseEntry &&
    git('ls-tree',head,'--',releaseScript)===splitReleaseEntry;
  const buildInputs = transportSplit ? paths.filter(path=>path!==releaseScript) : paths;
  return {build:affectedComponents(buildInputs).includes(component),head,baseline,paths};
}
export function selectComponents({baselines,target='auto',decide=decideFromBaseline,root='.'}) {
 if(!['auto','all','maintenance',...components].includes(target))throw Error('Invalid target');
 return Object.fromEntries(components.map(component=>{
  const selected=['auto','all',component].includes(target);
  return [component,selected?decide({root,component,baseline:baselines[component]}).build:false];
 }));
}
export function serverBaseline(api) {
 const runs=api('actions/workflows/verify-and-publish.yml/runs?branch=main&status=completed&per_page=100',{paginate:true}).flatMap(p=>p.workflow_runs);
 for(const run of runs.filter(r=>['push','workflow_dispatch'].includes(r.event)&&r.head_branch==='main')) {
  const jobs=api(`actions/runs/${run.id}/jobs?filter=latest&per_page=100`,{paginate:true}).flatMap(p=>p.jobs);
  if(jobs.some(j=>j.name==='Server'&&j.conclusion==='success'))return run.head_sha;
 }
 return null;
}
export function main() {
  const api=github(process.env.GITHUB_REPOSITORY);
  const native=verifiedPublications(api);
  // A server baseline is recorded only by a successful server job, not a successful workflow.
  const server=serverBaseline(api);
  const result=selectComponents({baselines:{android:native.android?.manifest.sourceCommit??null,windows:native.windows?.manifest.sourceCommit??null,server},target:process.env.TARGET_COMPONENT||'auto'});
  appendFileSync(process.env.GITHUB_OUTPUT,Object.entries(result).map(([k,v])=>`${k}=${v}\n`).join(''));
  console.log(JSON.stringify(result));
}
if(process.argv[1] && import.meta.url===pathToFileURL(resolve(process.argv[1])).href) main();
