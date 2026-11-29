using System.Net;
using System.Text;
using System.Text.Json;
using Services.Core;
using Xunit;
namespace Services.Core.Tests;
public sealed class ProtocolTests
{
    [Theory]
    [InlineData("http://example.org")][InlineData("https://user:pass@example.org")]
    [InlineData("https://example.org/prefix")][InlineData("https://example.org?x=1")][InlineData("https://example.org#fragment")]
    public void Unsafe_origins_rejected(string url) => Assert.Throws<ArgumentException>(() => ServicesClient.ValidateOrigin(url));
    [Fact]
    public async Task Real_http_login_sends_origin_restores_cookie_and_inspects_inventory()
    {
        using var server = new Loopback();
        var serving = server.Serve(4, async c => {
            Assert.Equal(server.Origin, c.Request.Headers["Origin"]);
            if (c.Request.Url!.AbsolutePath == "/api/auth/login") {
                var body = await new StreamReader(c.Request.InputStream).ReadToEndAsync();
                Assert.Contains("\"username\":\"admin\"", body);
                c.Response.Headers.Add("Set-Cookie", "services_session=opaque-token; Path=/; HttpOnly; SameSite=Strict");
                await server.Json(c, "{\"user\":{\"id\":\"a\",\"username\":\"admin\",\"role\":\"admin\"}}");
            } else {
                Assert.Equal("opaque-token", c.Request.Cookies["services_session"]?.Value);
                await server.Json(c, c.Request.Url.AbsolutePath == "/api/projects" ? "{\"projects\":[{\"name\":\"site\",\"status\":\"healthy\",\"containers\":[]}]}" : "{\"user\":{\"id\":\"a\",\"username\":\"admin\",\"role\":\"admin\"}}");
            }
        });
        using var client = new ServicesClient(server.Origin);
        Assert.Equal("admin", (await client.LoginAsync("admin", "not-persisted", default)).Username);
        var cookie = client.ExportSession();
        Assert.Equal("opaque-token", cookie);
        using var restored = new ServicesClient(server.Origin, cookie);
        Assert.Equal("admin", (await restored.MeAsync(default)).Username);
        Assert.Equal("site", Assert.Single(await restored.ProjectsAsync(default)).Name);
        await client.MeAsync(default);
        await serving;
    }
    [Fact]
    public async Task Redirect_never_forwards_credentials_and_401_expires_session()
    {
        using var server = new Loopback();
        int expired = 0;
        var serving = server.Serve(2, c => {
            if (c.Request.Url!.AbsolutePath == "/api/projects") { c.Response.StatusCode=302; c.Response.RedirectLocation="https://example.org/stolen"; }
            else c.Response.StatusCode=401;
            c.Response.Close(); return Task.CompletedTask;
        });
        using var client = new ServicesClient(server.Origin, "token");
        client.Expired += () => expired++;
        await Assert.ThrowsAsync<ApiException>(() => client.ProjectsAsync(default));
        await Assert.ThrowsAsync<SessionExpiredException>(() => client.MeAsync(default));
        Assert.Equal(1,expired);
        Assert.Null(client.ExportSession());
        await serving;
    }
    [Fact]
    public async Task Log_query_keeps_opaque_cursors_and_server_order_and_requires_explicit_reset()
    {
        using var server = new Loopback();
        var serving = server.Serve(2, async c => {
            Assert.Equal("project & /",c.Request.QueryString["project"]);
            Assert.Equal("200",c.Request.QueryString["limit"]);
            Assert.Equal("opaque+/=",c.Request.QueryString["cursor"]);
            Assert.Null(c.Request.QueryString["after"]);
            if(c.Request.QueryString["container"]=="gone") { c.Response.StatusCode=409; c.Response.Close(); return; }
            await server.Json(c,"{\"entries\":[{\"id\":\"z\",\"timestamp\":\"now\",\"containerId\":\"id\",\"container\":\"web\",\"stream\":\"stdout\",\"message\":\"one\"},{\"id\":\"a\",\"timestamp\":\"now\",\"containerId\":\"id\",\"container\":\"web\",\"stream\":\"stderr\",\"message\":\"two\"}],\"hasMore\":true,\"nextCursor\":\"next\",\"nextAfter\":\"after\",\"warnings\":[{\"container\":\"other\",\"message\":\"partial\"}]}");
        });
        using var client = new ServicesClient(server.Origin);
        await Assert.ThrowsAsync<ArgumentException>(()=> client.LogsAsync(new("p",Cursor:"x",After:"y"),default));
        var page = await client.LogsAsync(new("project & /",Cursor:"opaque+/="),default);
        Assert.Equal(new[]{"z","a"},page.Entries.Select(x=>x.Id));
        Assert.Equal("partial",Assert.Single(page.Warnings).Message);
        await Assert.ThrowsAsync<LogResetRequiredException>(()=>client.LogsAsync(new("project & /","gone","opaque+/="),default));
        await serving;
    }
    [Fact]
    public async Task Project_submission_sends_only_exact_verified_targets_and_returns_real_operation()
    {
        using var server=new Loopback();
        var serving=server.Serve(2,async c=>{
            Assert.Equal("POST",c.Request.HttpMethod);
            Assert.Equal(server.Origin,c.Request.Headers["Origin"]);
            Assert.Equal("token",c.Request.Cookies["services_session"]?.Value);
            if(c.Request.RawUrl=="/api/projects/a%20%26%20b/update-review") {
                Assert.Null(c.Request.Headers["Idempotency-Key"]);
                await server.Json(c,ReviewResponse);
                return;
            }
            Assert.Equal("/api/projects/a%20%26%20b/update",c.Request.RawUrl);
            Assert.True(Guid.TryParseExact(c.Request.Headers["Idempotency-Key"],"N",out _));
            Assert.StartsWith("application/json",c.Request.ContentType);
            using var body=await JsonDocument.ParseAsync(c.Request.InputStream);
            Assert.Equal("targets",Assert.Single(body.RootElement.EnumerateObject()).Name);
            var target=Assert.Single(body.RootElement.GetProperty("targets").EnumerateArray());
            Assert.Equal(3,target.EnumerateObject().Count());
            Assert.Equal("web",target.GetProperty("service").GetString());
            Assert.Equal("ghcr.io/acme/web:latest",target.GetProperty("reference").GetString());
            Assert.Equal(Proposed,target.GetProperty("digest").GetString());
            await server.Json(c,UpdateReceipt(body.RootElement.GetProperty("targets")));
        });
        using var client=new ServicesClient(server.Origin,"token");
        var review=await client.ReviewProjectUpdateAsync(ObservedProject,default);
        Assert.Equal("web",Assert.Single(review.Targets).Service);
        using var anotherClient=new ServicesClient(server.Origin,"another-token");
        await Assert.ThrowsAsync<InvalidOperationException>(()=>anotherClient.UpdateProjectAsync(review,default));
        Assert.Equal("op-1",(await client.UpdateProjectAsync(review,default)).Id);
        await Assert.ThrowsAsync<InvalidOperationException>(()=>client.UpdateProjectAsync(review,default));
        await serving;
    }
    const string Proposed="sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa";
    const string Current="sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb";
    const string Reference="ghcr.io/acme/web:latest";
    static Project ObservedProject=>new(){Name="a & b",UpdateAvailable=true,Containers=[
        new(){Id="cached",Project="a & b",Service="web",Image=Reference,State="running",UpdateAvailable=true,UpdateStatus="available"}
    ]};
    static readonly string ReviewResponse=$$$"""
        {"project":{"name":"a & b","updateAvailable":true,"containers":[
          {"id":"a","project":"a & b","service":"web","image":"ghcr.io/acme/web:latest","state":"running","updateAvailable":true,"updateStatus":"available","currentDigest":"{{{Current}}}","proposedDigest":"{{{Proposed}}}"},
          {"id":"b","project":"a & b","service":"web","image":"ghcr.io/acme/web:latest","state":"running","updateAvailable":true,"updateStatus":"available","currentDigest":"{{{Current}}}","proposedDigest":"{{{Proposed}}}"},
          {"id":"c","project":"a & b","service":"db","image":"postgres:16","state":"running","updateStatus":"current","currentDigest":"{{{Current}}}"}
        ]}}
        """;

    [Theory]
    [InlineData(404)][InlineData(502)]
    public async Task Unavailable_or_legacy_review_fails_closed(int status)
    {
        using var server=new Loopback();
        var serving=server.Serve(1,c=>{
            Assert.EndsWith("/update-review",c.Request.RawUrl);
            c.Response.StatusCode=status;c.Response.Close();return Task.CompletedTask;
        });
        using var client=new ServicesClient(server.Origin,"token");
        Assert.Equal(status,(await Assert.ThrowsAsync<ApiException>(()=>client.ReviewProjectUpdateAsync(ObservedProject,default))).Status);
        await serving;
    }

    [Theory]
    [InlineData("web",Reference,"running","current",ProjectReviewState.AlreadyCurrent)]
    [InlineData("db",Reference,"running","current",ProjectReviewState.UnableToVerify)]
    [InlineData("web","ghcr.io/acme/web:different","running","current",ProjectReviewState.UnableToVerify)]
    [InlineData("web",Reference,"exited","current",ProjectReviewState.UnableToVerify)]
    [InlineData("web",Reference,"running","unknown",ProjectReviewState.UnableToVerify)]
    public async Task Review_without_targets_requires_the_original_service_reference_to_be_current(
        string service,string reference,string state,string status,ProjectReviewState expected)
    {
        using var server=new Loopback();
        var serving=server.Serve(1,c=>server.Json(c,$$$"""
            {"project":{"name":"a & b","containers":[{"id":"new-id","project":"a & b","service":"{{{service}}}","image":"{{{reference}}}","state":"{{{state}}}","updateStatus":"{{{status}}}","currentDigest":"{{{Current}}}"}]}}
            """));
        using var client=new ServicesClient(server.Origin,"token");
        var review=await client.ReviewProjectUpdateAsync(ObservedProject,default);
        Assert.Equal(expected,review.State);
        Assert.Empty(review.Targets);
        await Assert.ThrowsAsync<InvalidOperationException>(()=>client.UpdateProjectAsync(review,default));
        await serving;
    }

    [Theory]
    [InlineData("current",Proposed,Reference,"running",false,null,true)]
    [InlineData("current",Current,Reference,"running",false,null,false)]
    [InlineData("unknown",Proposed,Reference,"running",false,null,false)]
    [InlineData("current",Proposed,"nginx:different","running",false,null,false)]
    [InlineData("current",Proposed,Reference,"running",true,null,false)]
    [InlineData("current",Proposed,Reference,"running",false,"missing",false)]
    [InlineData("unknown",Current,Reference,"exited",false,null,true)]
    public async Task Every_running_target_replica_must_be_eligible_and_verified_for_the_exact_target(
        string status,string digest,string reference,string state,bool oneShot,string? monitorStatus,bool allowed)
    {
        using var server=new Loopback();
        var offered=ObservedProject.Containers[0] with { CurrentDigest=Current,ProposedDigest=Proposed };
        var replica=offered with { Id="replica",UpdateAvailable=false,UpdateStatus=status,CurrentDigest=digest,
            ProposedDigest=null,Image=reference,State=state,OneShot=oneShot,MonitorStatus=monitorStatus };
        var response=JsonSerializer.Serialize(new{Project=ObservedProject with {Containers=[offered,replica]}},JsonSerializerOptions.Web);
        var serving=server.Serve(1,c=>server.Json(c,response));
        using var client=new ServicesClient(server.Origin,"token");
        var review=await client.ReviewProjectUpdateAsync(ObservedProject,default);
        Assert.Equal(allowed?ProjectReviewState.Available:ProjectReviewState.UnableToVerify,review.State);
        if(allowed)Assert.Equal(new ProjectUpdateTarget("web",Reference,Proposed),Assert.Single(review.Targets));
        else
        {
            Assert.Empty(review.Targets);
            await Assert.ThrowsAsync<InvalidOperationException>(()=>client.UpdateProjectAsync(review,default));
        }
        await serving;
    }

    [Theory]
    [InlineData("exited",false,null)]
    [InlineData("running",true,null)]
    [InlineData("running",false,"missing")]
    public async Task An_ineligible_offer_cannot_create_a_review(string state,bool oneShot,string? monitorStatus)
    {
        using var server=new Loopback();
        var offered=ObservedProject.Containers[0] with { CurrentDigest=Current,ProposedDigest=Proposed,
            State=state,OneShot=oneShot,MonitorStatus=monitorStatus };
        var response=JsonSerializer.Serialize(new{Project=ObservedProject with {Containers=[offered]}},JsonSerializerOptions.Web);
        var serving=server.Serve(1,c=>server.Json(c,response));
        using var client=new ServicesClient(server.Origin,"token");
        var review=await client.ReviewProjectUpdateAsync(ObservedProject,default);
        Assert.Equal(ProjectReviewState.UnableToVerify,review.State);
        Assert.Empty(review.Targets);
        await serving;
    }

    [Fact]
    public async Task Rollback_is_reported_but_cannot_be_submitted()
    {
        using var server=new Loopback();
        var rollbackOnly=ReviewResponse.Replace("\"updateAvailable\":true,","")
            .Replace("\"available\"","\"rollback\"");
        var serving=server.Serve(1,c=>server.Json(c,rollbackOnly));
        using var client=new ServicesClient(server.Origin,"token");
        var review=await client.ReviewProjectUpdateAsync(ObservedProject,default);
        Assert.Equal(new[]{"web"},review.RollbackServices);
        Assert.Empty(review.Targets);
        await Assert.ThrowsAsync<InvalidOperationException>(()=>client.UpdateProjectAsync(review,default));
        await serving;
    }

    [Theory]
    [InlineData("{")]
    [InlineData("{\"id\":\"op-1\",\"project\":\"a & b\",\"action\":\"update\",\"state\":\"queued\"}")]
    [InlineData("{\"id\":\"op-1\",\"project\":\"a & b\",\"action\":\"reviewed update project\",\"state\":\"queued\"}")]
    [InlineData("{\"id\":\"op-1\",\"project\":\"a & b\",\"state\":\"queued\"}")]
    public async Task Invalid_mutation_acknowledgement_is_uncertain_and_consumes_review(string acknowledgement)
    {
        using var server=new Loopback();
        int requests=0;
        var serving=server.Serve(2,c=>server.Json(c,++requests==1?ReviewResponse:acknowledgement));
        using var client=new ServicesClient(server.Origin,"token");
        var review=await client.ReviewProjectUpdateAsync(ObservedProject,default);
        await Assert.ThrowsAsync<MutationUncertainException>(()=>client.UpdateProjectAsync(review,default));
        await Assert.ThrowsAsync<InvalidOperationException>(()=>client.UpdateProjectAsync(review,default));
        await serving;
    }
    static string UpdateReceipt(object? targets)=>JsonSerializer.Serialize(
        new{id="op-1",project="a & b",action="update project",state="queued",updateTargets=targets},JsonSerializerOptions.Web);

    [Theory]
    [InlineData("reordered")]
    [InlineData("missing array")]
    [InlineData("null array")]
    [InlineData("empty array")]
    [InlineData("missing tuple")]
    [InlineData("null tuple")]
    [InlineData("extra tuple")]
    [InlineData("duplicate tuple")]
    [InlineData("wrong service")]
    [InlineData("wrong reference")]
    [InlineData("wrong digest")]
    [InlineData("missing digest")]
    public async Task Mutation_acknowledgement_requires_exact_approved_tuple_set(string variant)
    {
        using var server=new Loopback();
        var web=new ProjectUpdateTarget("web",Reference,Proposed);
        var db=new ProjectUpdateTarget("db","postgres:16",Proposed);
        var offered=ObservedProject.Containers[0] with {CurrentDigest=Current,ProposedDigest=Proposed};
        var response=JsonSerializer.Serialize(new{Project=ObservedProject with {Containers=[offered,
            offered with {Id="db",Service=db.Service,Image=db.Reference}]}},JsonSerializerOptions.Web);
        object? targets=variant switch {
            "reordered"=>new[]{db,web},
            "missing array" or "null array"=>null,
            "empty array"=>Array.Empty<ProjectUpdateTarget>(),
            "missing tuple"=>new[]{web},
            "null tuple"=>(object)new ProjectUpdateTarget?[]{web,null},
            "extra tuple"=>new[]{web,db,db with {Service="sidecar"}},
            "duplicate tuple"=>new[]{web,web},
            "wrong service"=>new[]{web,db with {Service="DB"}},
            "wrong reference"=>new[]{web,db with {Reference="postgres:17"}},
            "wrong digest"=>new[]{web,db with {Digest=Current}},
            "missing digest"=>new object[]{web,new{db.Service,db.Reference}},
            _=>throw new ArgumentOutOfRangeException(nameof(variant))
        };
        var acknowledgement=UpdateReceipt(targets);
        if(variant=="missing array")acknowledgement=acknowledgement.Replace(",\"updateTargets\":null","");
        var serving=server.Serve(2,c=>c.Request.Url!.AbsolutePath.EndsWith("/update-review")
            ?server.Json(c,response):server.Json(c,acknowledgement));
        using var client=new ServicesClient(server.Origin,"token");
        var review=await client.ReviewProjectUpdateAsync(ObservedProject,default);
        Assert.Equal(new[]{web,db},review.Targets);
        if(variant=="reordered")Assert.Equal("op-1",(await client.UpdateProjectAsync(review,default)).Id);
        else await Assert.ThrowsAsync<MutationUncertainException>(()=>client.UpdateProjectAsync(review,default));
        await serving;
        await Assert.ThrowsAsync<InvalidOperationException>(()=>client.UpdateProjectAsync(review,default));
    }

    [Fact]
    public async Task Activity_can_read_older_operations_without_update_targets()
    {
        using var server=new Loopback();
        var serving=server.Serve(1,c=>server.Json(c,"""
            {"operations":[{"id":"legacy","project":"a & b","action":"update project","state":"complete"}]}
            """));
        using var client=new ServicesClient(server.Origin,"token");
        var operation=Assert.Single(await client.OperationsAsync(default));
        Assert.Equal("legacy",operation.Id);
        Assert.Empty(operation.UpdateTargets);
        await serving;
    }

    [Fact]
    public async Task Revoked_client_rejects_further_mutations_locally()
    {
        using var server=new Loopback();
        var serving=server.Serve(2,c=>{
            if(c.Request.Url!.AbsolutePath.EndsWith("/update-review"))return server.Json(c,ReviewResponse);
            c.Response.StatusCode=401;c.Response.Close();return Task.CompletedTask;
        });
        using var client=new ServicesClient(server.Origin,"token");
        var review=await client.ReviewProjectUpdateAsync(ObservedProject,default);
        await Assert.ThrowsAsync<SessionExpiredException>(()=>client.MeAsync(default));
        using var cancelled=new CancellationTokenSource();cancelled.Cancel();
        await Assert.ThrowsAsync<SessionExpiredException>(()=>client.UpdateProjectAsync(review,cancelled.Token));
        await serving;
    }
    internal sealed class Loopback : IDisposable
    {
        readonly HttpListener listener=new();
        public string Origin {get;}
        public Loopback() { var tcp=new System.Net.Sockets.TcpListener(IPAddress.Loopback,0);tcp.Start();int port=((IPEndPoint)tcp.LocalEndpoint).Port;tcp.Stop();Origin=$"http://127.0.0.1:{port}";listener.Prefixes.Add(Origin+"/");listener.Start(); }
        public Task Serve(int count,Func<HttpListenerContext,Task> handler)=>Task.Run(async()=>{for(int i=0;i<count;i++) await handler(await listener.GetContextAsync().WaitAsync(TimeSpan.FromSeconds(10)));});
        public async Task Json(HttpListenerContext c,string json){c.Response.ContentType="application/json";byte[] b=Encoding.UTF8.GetBytes(json);c.Response.ContentLength64=b.Length;await c.Response.OutputStream.WriteAsync(b);c.Response.Close();}
        public void Dispose()=>listener.Close();
    }
}
