import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const root=new URL('../app/src/main/',import.meta.url);
test('native launcher uses Services pulse branding rather than a generic app icon',()=>{
 const manifest=readFileSync(new URL('AndroidManifest.xml',root),'utf8');
 assert.match(manifest,/android:icon="@drawable\/ic_services"/);
 const icon=readFileSync(new URL('res/drawable/ic_services.xml',root),'utf8');
 assert.match(icon,/M5 16h5l4-9 5 18 3-9h5/);
 assert.match(icon,/#23695b/);assert.match(icon,/#fffefa/);
});
