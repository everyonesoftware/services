import {spawn} from 'node:child_process';
import {fileURLToPath} from 'node:url';
const repo=fileURLToPath(new URL('../../../',import.meta.url));
const fixture=spawn('go',['run','./apps/windows/validation/server-fixture'],{cwd:repo,stdio:['pipe','pipe','inherit']});
let output='',started=false,finished=false,check;
function finish(code){if(finished)return;finished=true;process.exitCode=code;clearTimeout(timeout);fixture.stdin.end();}
const timeout=setTimeout(()=>{console.error('Real server integration timed out');check?.kill();finish(1);},120000);
fixture.stdin.on('error',()=>{});
fixture.on('error',error=>{console.error(error.message);finish(1);});
fixture.stdout.on('data',data=>{
 output+=data;const match=output.match(/READY (http:\/\/127\.0\.0\.1:\d+)/);if(!match||started)return;started=true;
 check=spawn('dotnet',['run','--project','apps/windows/validation/ServerChecks/ServerChecks.csproj','-c','Release','--',match[1]],{cwd:repo,stdio:'inherit'});
 check.on('error',error=>{console.error(error.message);finish(1);});
 check.on('exit',code=>finish(code??1));
});
fixture.on('exit',code=>{if(!finished){console.error('Go fixture exited prematurely',code);check?.kill();finish(1);}});
for(const signal of ['SIGINT','SIGTERM'])process.on(signal,()=>{check?.kill();finish(1);});
