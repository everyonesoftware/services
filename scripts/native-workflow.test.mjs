import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import {runInNewContext} from 'node:vm';

const workflow=readFileSync(new URL('../.github/workflows/verify-and-publish.yml',import.meta.url),'utf8');
// Inspect the actual checked-in workflow, not an orchestration fixture. Syntax is
// validated separately with actionlint; these assertions pin the integration policy.
const jobs=Object.fromEntries([...workflow.matchAll(/^  ([\w-]+):\n([\s\S]*?)(?=^  [\w-]+:\n|(?![\s\S]))/gm)].filter(m=>/^    (?:name|runs-on):/m.test(m[2])).map(m=>[m[1],m[2]]));
const condition=block=>/^    if: (.+)$/m.exec(block)?.[1];
function eligible(expression,{android='skipped',windows='skipped',verify='success',ref='refs/heads/main',event='push',cancelled=false}={}) {
 assert.ok(expression,'missing job condition');
 return runInNewContext(expression,{always:()=>true,cancelled:()=>cancelled,github:{ref,event_name:event},needs:{verify:{result:verify},android:{result:android},windows:{result:windows}}});
}
test('verified selection is the sole source of component outputs with full Git history',()=>{
 assert.match(jobs.verify,/uses: actions\/checkout@[^\n]+\n        with:\n          fetch-depth: 0/);
 assert.match(jobs.verify,/id: detect\n        env:\n          GH_TOKEN: \$\{\{ github.token \}\}\n          TARGET_COMPONENT: \$\{\{ github.event_name == 'workflow_dispatch' && inputs.component \|\| 'auto' \}\}\n        run: node scripts\/native-selection\.mjs/);
 for(const platform of ['android','windows','server'])assert.match(jobs.verify,new RegExp(`^      ${platform}: \\$\\{\\{ steps\\.detect\\.outputs\\.${platform} \\}\\}$`,'m'));
 assert.match(jobs.publish,/if: github.event_name != 'pull_request' && needs.verify.outputs.server == 'true'/);
 // The release depends on verification and the native builders only: server or
 // notification failure cannot suppress publishing successful native outputs.
 assert.match(jobs.release,/^    needs: \[verify, android, windows\]$/m);
});
test('final release publishes successful native output despite another failed platform, including docs-only refresh',()=>{
 const expression=condition(jobs.release);
 for(const android of ['success','failure','skipped'])for(const windows of ['success','failure','skipped'])assert.equal(eligible(expression,{android,windows}),true,`${android}/${windows}`);
 for(const options of [{verify:'failure'},{event:'pull_request'},{ref:'refs/tags/v0.1.2'},{cancelled:true}])assert.equal(eligible(expression,options),false);
 assert.match(jobs.release,/needs: \[verify, android, windows\]/);
 for(const platform of ['android','windows']) {
  assert.match(jobs.release,new RegExp(`if: needs\\.${platform}\\.result == 'success'\\n        uses: actions/download-artifact@`));
  assert.match(jobs.release,new RegExp(`if \\[\\[ "\\$${platform.toUpperCase()}_RESULT" == success \\]\\]; then args\\+=\\(--${platform} dist/${platform}\\); fi`));
 }
});
test('only final release has repository write permission and can inspect source Actions provenance',()=>{
 assert.match(workflow,/^permissions:\n  contents: read\n  actions: read\n/m);
 assert.match(jobs.release,/    permissions:\n      contents: write\n      actions: read\n/);
 for(const [id,block] of Object.entries(jobs))if(id!=='release')assert.doesNotMatch(block,/contents: write/,id);
 assert.deepEqual(Object.entries(jobs).filter(([,block])=>/packages: write/.test(block)).map(([id])=>id),['publish']);
 assert.deepEqual(Object.entries(jobs).filter(([,block])=>/id-token: write/.test(block)).map(([id])=>id),['notify']);
});
test('download refresh runs after publication failure too, without masking the publication failure',()=>{
 assert.match(jobs.release,/name: Refresh README[^\n]*\n        if: \$\{\{ !cancelled\(\) \}\}\n        run: node scripts\/current-downloads\.mjs --publish/);
 assert.doesNotMatch(jobs.release,/continue-on-error:/);
});
test('one builder per native platform retains runtime gates and the server capture/retry chain',()=>{
 assert.deepEqual(Object.keys(jobs),['verify','publish','android','windows','release','notify','notification-failure']);
 for(const platform of ['android','windows']) {
  assert.match(jobs[platform],/needs: verify/);
  assert.match(jobs[platform],new RegExp(`if: needs\\.verify\\.outputs\\.${platform} == 'true'`));
  assert.doesNotMatch(jobs[platform],/contents: write|native-release\.mjs publish/);
 }
 assert.match(jobs.android,/:app:testDebugUnitTest :app:lintDebug :app:assembleDebug/);
 assert.match(jobs.android,/Missing release signing secret/);
 assert.match(jobs.windows,/test-windows-installer\.ps1/);
 assert.ok(jobs.windows.indexOf('test-windows-installer.ps1')<jobs.windows.indexOf('Retain smoke-tested Windows inventory'));
 assert.match(jobs.publish,/build-args: APP_VERSION=\$\{\{ needs\.verify\.outputs\.version \}\}/);
 assert.match(jobs.publish,/PUBLISHED_DIGEST: \$\{\{ steps\.push\.outputs\.digest \}\}/);
 assert.match(jobs.publish,/run: node scripts\/publish-notification\.mjs capture/);
 assert.match(jobs.publish,/name: \$\{\{ steps\.capture\.outputs\.artifact \}\}/);
 assert.match(jobs.notify,/needs: publish/);
 assert.match(jobs.notify,/name: \$\{\{ needs\.publish\.outputs\.notification_artifact \}\}/);
 assert.match(jobs.notify,/digest-mismatch: error/);
 assert.match(jobs.notify,/run: node scripts\/publish-notification\.mjs send/);
 assert.match(workflow,/^  queue: max$/m);
});
