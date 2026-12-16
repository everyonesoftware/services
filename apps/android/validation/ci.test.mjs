import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const workflow=readFileSync(new URL('../../../.github/workflows/verify-and-publish.yml',import.meta.url),'utf8').replaceAll('\r\n','\n');
const android=workflow.split('\n  android:\n')[1]?.split('\n  windows:\n')[0];
test('one Android build job gates signed packaging on real emulator tests and retains diagnostics',()=>{
 assert.ok(android);
 assert.match(android,/reactivecircus\/android-emulator-runner@v2/);
 assert.match(android,/connectedDebugAndroidTest/);
 assert.match(android,/services-android-smoke-/);
 assert.ok(android.indexOf('connectedDebugAndroidTest')<android.indexOf('name: Build and verify signed Android release'));
 assert.match(android,/if: always\(\)/);
});
