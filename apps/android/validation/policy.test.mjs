import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const ui=readFileSync(new URL('../app/src/main/java/com/everyonesoftware/services/MainActivity.kt',import.meta.url),'utf8');
test('Monitor UI consumes observed-health and operation policy rather than aggregate running status',()=>{
 assert.match(ui,/"Attention"->projectNeedsAttention\(p\)/);
 assert.match(ui,/model\.connection == "stale"/);
 assert.match(ui,/enabled=!model\.busy && model\.connection == "connected"/);
 assert.match(ui,/canReviewProject\(project,model\.snapshot\?\.operations\.orEmpty\(\)\)/);
 assert.doesNotMatch(ui,/p\.status!="healthy"/);
});
