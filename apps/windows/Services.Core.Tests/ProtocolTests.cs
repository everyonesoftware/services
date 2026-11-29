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
    public async Task Project_submission_encodes_name_and_returns_real_operation_without_retry()
    {
        using var server=new Loopback();
        var serving=server.Serve(1,async c=>{
            Assert.Equal("POST",c.Request.HttpMethod);
            Assert.Equal(server.Origin,c.Request.Headers["Origin"]);
            Assert.Contains("a%20%26%20b",c.Request.RawUrl);
            await server.Json(c,"{\"id\":\"op-1\",\"project\":\"a & b\",\"state\":\"queued\",\"messages\":[]}");
        });
        using var client=new ServicesClient(server.Origin);
        Assert.Equal("op-1",(await client.UpdateProjectAsync("a & b",default)).Id);
        await serving;
    }
    [Fact]
    public async Task Revoked_client_rejects_further_mutations_locally()
    {
        using var server=new Loopback();
        var serving=server.Serve(1,c=>{c.Response.StatusCode=401;c.Response.Close();return Task.CompletedTask;});
        using var client=new ServicesClient(server.Origin,"token");
        await Assert.ThrowsAsync<SessionExpiredException>(()=>client.MeAsync(default));
        using var cancelled=new CancellationTokenSource();cancelled.Cancel();
        await Assert.ThrowsAsync<SessionExpiredException>(()=>client.UpdateProjectAsync("site",cancelled.Token));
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
