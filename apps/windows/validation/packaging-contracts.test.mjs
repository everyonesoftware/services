import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
test('native Windows packaging runs every wiring and branding validation before publish',()=>{
 const script=readFileSync(new URL('../scripts/build-windows-installer.ps1',import.meta.url),'utf8');
 assert.match(script,/node --test validation\/\*\.test\.mjs/);
 assert.ok(script.indexOf('node --test')<script.indexOf('dotnet publish'));
});
