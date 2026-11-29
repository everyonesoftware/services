using Services.Core;
static void Require(bool ok,string message){if(!ok)throw new Exception(message);}
using var client=new ServicesClient(args[0]);
var user=await client.LoginAsync("native-test","fixture-password-only",default);Require(user.Role=="admin","real server login");
string token=client.ExportSession()??throw new Exception("missing real cookie");
using var restored=new ServicesClient(args[0],token);Require((await restored.MeAsync(default)).Username==user.Username,"cookie restore");
var projects=await client.ProjectsAsync(default);Require(projects.Length==1&&projects[0].Name=="native-fixture","actual inventory");
var monitor=await client.MonitorAsync(default);Require(monitor.Health(DateTimeOffset.UtcNow)=="Monitoring connected","actual monitor connected: "+monitor.Health(DateTimeOffset.UtcNow));
Require((await client.OperationsAsync(default)).Length==0,"initial Activity");
var publishers=await client.PublishersAsync(default);Require(!publishers.Available,"unconfigured publisher honestly unavailable");
await client.CheckImagesAsync(default);
projects=await client.ProjectsAsync(default);Require(projects[0].CanUpdate,"actual compose metadata update eligibility");
var page=await client.LogsAsync(new("native-fixture"),default);Require(page.Entries.Any(e=>e.Message=="native boundary evidence"),"actual dashboard bounded logs");
var operation=await client.UpdateProjectAsync("native-fixture",default);Require(!string.IsNullOrEmpty(operation.Id),"real accepted operation");
for(int i=0;i<50;i++){var operations=await client.OperationsAsync(default);var op=operations.FirstOrDefault(o=>o.Id==operation.Id);if(op?.State=="complete")break;if(op?.State=="error")throw new Exception("fixture update failed");if(i==49)throw new Exception("operation did not finish");await Task.Delay(100);}
await client.LogoutAsync(default);bool expired=false;restored.Expired+=()=>expired=true;try{await restored.MeAsync(default);throw new Exception("revoked session accepted");}catch(SessionExpiredException){}Require(expired,"401 session expiration");
Console.WriteLine("PASS: real Go dashboard auth / cookie restore / projects / monitor / Activity / publisher availability / image check / reviewed-operation protocol / logs / logout revocation");
