import test from 'node:test';
import assert from 'node:assert/strict';
import {execFileSync} from 'node:child_process';
import {readFileSync} from 'node:fs';
import {fileURLToPath} from 'node:url';
test('native Windows packaging runs every wiring and branding validation before publish',()=>{
 const script=readFileSync(new URL('../scripts/build-windows-installer.ps1',import.meta.url),'utf8');
 assert.match(script,/node --test validation\/\*\.test\.mjs/);
 assert.ok(script.indexOf('node --test')<script.indexOf('dotnet publish'));
});

test('installer creates a vendor-scoped Services shortcut, not generic root or desktop links',()=>{
 const script=readFileSync(new URL('../scripts/build-windows-installer.ps1',import.meta.url),'utf8');
 const pack=script.split(/\r?\n/).find(line=>line.includes('run vpk -- pack'));
 assert.ok(pack, 'the pinned Velopack pack invocation must exist');
 assert.match(pack,/--packId ServicesWindows\b/);
 assert.match(pack,/--packTitle Services\b/);
 assert.match(pack,/--packAuthors EveryoneSoftware\b/);
 assert.match(pack,/--shortcuts StartMenu\s/);
});

test('Windows console exemption preserves installed shortcut ownership checks',()=>{
 const policy=fileURLToPath(new URL('./shortcut-policy.ps1',import.meta.url));
 const result=execFileSync('pwsh',['-NoProfile','-NonInteractive','-File',policy],{encoding:'utf8'});
 assert.match(result,/Services shortcut policy passed/);
});
